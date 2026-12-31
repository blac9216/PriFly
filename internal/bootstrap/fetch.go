//go:build linux

// Package bootstrap fetches the owner-selected revision of a private bootstrap
// Git repository and verifies it before anything is decrypted. It returns only
// non-secret bytes: the manifest and the still-encrypted secrets file.
//
// It builds only for Linux: the host platform P1 in docs/reference/deployment-parameters.md
// fixes, and the only one runGit's process-lifetime handling is tested on.
package bootstrap

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Fixed repository layout and manifest schema.
const (
	ManifestPath   = "bootstrap.json"
	SecretsPath    = "secrets.json.age"
	ReadmePath     = "README.md"
	ManifestSchema = "prifly.bootstrap/v1"
)

// Size guards, checked with git cat-file -s before a blob is read. No planning document fixes a value: these
// are implementation guards sized to the Recovery Kit contents in docs/explanation/recovery.md, a non-secret
// manifest of identities, references and coordinates and one encrypted file of structured credentials.
const (
	MaxManifestBytes = 64 << 10
	MaxSecretsBytes  = 1 << 20
)

// Fetch bounds. The fetch takes only the selected commit (--depth=1), so history does not count, and writes it as one
// pack beside that pack's index files and a few small metadata files. MaxFetchFileBytes bounds each file a Git
// invocation writes while it runs: it is the file-size resource limit of the shell leading the invocation, so the
// kernel stops a write at the bound. MaxFetchTotalBytes bounds the sum of the regular files the fetch leaves, checked
// before anything reads them; files git writes and removes again while it runs are not in that sum. No planning
// document fixes a value: these are implementation guards. The file bound, a multiple of 512, holds both guarded files
// with room for README.md and object overhead; the total also holds that pack's index files when it has few objects.
const (
	MaxFetchFileBytes  = 4 << 20
	MaxFetchTotalBytes = 6 << 20
	// maxFetchEntries bounds the walk that sums the total; a fetch into the bare repository leaves a few dozen.
	maxFetchEntries = 1 << 10
)

// Failure classes. Errors wrap exactly one of these and never carry the
// repository locator, Git output or file contents.
var (
	ErrMutableRef = errors.New("bootstrap: revision must be a full 40-hex commit id")
	ErrFetch      = errors.New("bootstrap: fetch of selected revision failed")
	ErrTree       = errors.New("bootstrap: revision tree has a disallowed entry")
	ErrManifest   = errors.New("bootstrap: manifest invalid")
	ErrDigest     = errors.New("bootstrap: secrets digest does not match manifest")
	ErrTooLarge   = errors.New("bootstrap: file exceeds its size guard")
	ErrFetchBound = errors.New("bootstrap: fetch reached its size bound")
)

// Request names the Recovery Kit inputs for one fetch.
type Request struct {
	Repository string // Git locator of the private bootstrap repository
	Revision   string // exact commit id selected by the owner
	FactoryID  string // expected Factory identity
	// SSHAuthSock (agent socket holding the separately held fetch credential) and KnownHostsFile
	// are references, never credential values, and ssh's only agent and host-key inputs; empty
	// selects no agent or no known host, so an ssh fetch fails closed.
	SSHAuthSock, KnownHostsFile string
}

// Manifest is the non-secret bootstrap.json.
type Manifest struct {
	Schema          string           `json:"schema"`
	FactoryID       string           `json:"factory_id"`
	SecretsPath     string           `json:"secrets_path"`
	SecretsSHA256   string           `json:"secrets_sha256"`
	RequiredSecrets []RequiredSecret `json:"required_secrets"`
	SecretSchema    string           `json:"secret_schema"`
	Release         string           `json:"release"` // the SHA-256 of the manifest of the release that this Factory runs
	Storage         Storage          `json:"storage"`
}

// Storage says where the Factory's bucket is. Its key is the secret "r2".
type Storage struct {
	Endpoint string `json:"endpoint"`
	Bucket   string `json:"bucket"`
	Region   string `json:"region"`
}

// RequiredSecret names, in the reviewed manifest, a secret the decrypted file must hold at exactly Generation.
type RequiredSecret struct {
	ID         string `json:"id"`
	Generation int    `json:"generation"`
}

// Verified is the result of a successful fetch. Secrets is still encrypted.
type Verified struct {
	Revision string
	Manifest Manifest
	Secrets  []byte
}

var (
	commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)
	digest   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	endpoint = regexp.MustCompile(`^https://[a-z0-9.-]+(:[0-9]+)?$`)
	label    = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`)
	// refPath is an absolute path with no character the shell or ssh token expansion interprets.
	refPath = regexp.MustCompile(`^(/[A-Za-z0-9._+-]+)+$`)
)

// hardening applies to every Git invocation: no hooks, and only the file,
// https and ssh transports.
var hardening = []string{"-c", "core.hooksPath=/dev/null", "-c", "protocol.allow=never",
	"-c", "protocol.file.allow=always", "-c", "protocol.https.allow=always", "-c", "protocol.ssh.allow=always"}

// isolatedEnv drops the inherited environment, so no system or global Git
// configuration, template, GIT_* or credential variable reaches the fetch. The
// allowlist is exactly: inherited PATH; HOME set to the private work directory;
// LC_ALL, GIT_CONFIG_NOSYSTEM, GIT_CONFIG_GLOBAL and GIT_TERMINAL_PROMPT fixed;
// and GIT_SSH_COMMAND fixed. OpenSSH finds ~ through the password database, not
// HOME, so that command reads no ssh configuration file (not even
// /etc/ssh/ssh_config), no default identity, and no agent or known-hosts file
// but the explicit references; it never prompts or accepts an unknown host key.
func isolatedEnv(home, sshAuthSock, knownHosts string) []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
		"GIT_SSH_COMMAND=ssh -F /dev/null -o IdentityFile=none -o IdentityAgent=" + cmp.Or(sshAuthSock, "none") +
			" -o UserKnownHostsFile=" + cmp.Or(knownHosts, "/dev/null") +
			" -o GlobalKnownHostsFile=/dev/null -o StrictHostKeyChecking=yes -o BatchMode=yes"}
}

// validRef accepts "" or a refPath naming an existing non-symlink entry of type typ (0: regular file).
func validRef(path string, typ os.FileMode) bool {
	fi, err := os.Lstat(path)
	return path == "" || refPath.MatchString(path) && err == nil && fi.Mode().Type() == typ
}

// gitGroup is the shell that leads each git invocation's own process group; git and the ssh it starts join that
// group. The shell waits in the background of git so that it can act on a signal: SIGTERM, which the kernel sends
// it as its parent-death signal the moment the process that started it dies, even by SIGKILL, makes it kill the
// whole group. Cancellation kills the group directly. Its file-size limit, $1 in POSIX 512-byte blocks, is inherited
// by git and everything git starts.
const gitGroup = `trap 'kill -KILL 0' TERM; ulimit -f "$1" || exit 126; shift; "$@" & wait $!`

func runGit(ctx context.Context, env []string, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/bin/sh", append(append([]string{"-c", gitGroup, "sh", strconv.Itoa(MaxFetchFileBytes / 512), "git"}, hardening...), args...)...)
	cmd.Dir, cmd.Env, cmd.Stderr = dir, env, io.Discard
	// Linux delivers Pdeathsig when the OS thread that started the shell exits; the Go runtime keeps its threads
	// unless a goroutine locked to one ends, which this module never does. WaitDelay bounds the wait if a
	// descendant left the group and holds the output pipe open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	cmd.WaitDelay = time.Second
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd.Output()
}

// Fetch retrieves req.Revision into a private repository under workDir, checks
// its tree, manifest and secrets digest, and removes everything it created
// before returning.
func Fetch(ctx context.Context, req Request, workDir string) (*Verified, error) {
	if !commitID.MatchString(req.Revision) {
		return nil, ErrMutableRef
	}
	if !validRef(req.SSHAuthSock, os.ModeSocket) || !validRef(req.KnownHostsFile, 0) {
		return nil, fmt.Errorf("%w: ssh agent socket or known-hosts reference unusable", ErrFetch)
	}
	tmp, err := os.MkdirTemp(workDir, "prifly-bootstrap-")
	if err != nil {
		return nil, fmt.Errorf("%w: work directory unavailable", ErrFetch)
	}
	defer os.RemoveAll(tmp)
	env, repo := isolatedEnv(tmp, req.SSHAuthSock, req.KnownHostsFile), filepath.Join(tmp, "repo.git")
	git := func(args ...string) ([]byte, error) { return runGit(ctx, env, repo, args...) }

	if _, err := runGit(ctx, env, tmp, "init", "--bare", "--quiet", "--template=", repo); err != nil {
		return nil, fmt.Errorf("%w: init", ErrFetch)
	}
	// fetch.unpackLimit=1 stores even a few objects as one pack rather than as loose files. maintenance.auto=false
	// keeps fetch from starting a detached git maintenance, which leaves the process group and could change the
	// repository while checkFetched walks it.
	_, err = git("-c", "fetch.unpackLimit=1", "-c", "maintenance.auto=false", "fetch", "--quiet", "--no-tags", "--depth=1",
		"--end-of-options", req.Repository, req.Revision+":refs/prifly/selected")
	if err := checkFetched(repo, err); err != nil {
		return nil, err
	}
	if out, err := git("rev-parse", "--verify", "--end-of-options", req.Revision+"^{commit}"); err != nil ||
		strings.TrimSpace(string(out)) != req.Revision {
		return nil, fmt.Errorf("%w: revision is not a commit", ErrFetch)
	}
	if tree, err := git("ls-tree", "-z", "--end-of-options", req.Revision); err != nil {
		return nil, fmt.Errorf("%w: tree unreadable", ErrFetch)
	} else if err := checkTree(tree); err != nil {
		return nil, err
	}
	manifestBytes, err := readBlob(git, req.Revision, ManifestPath, MaxManifestBytes)
	if err != nil {
		return nil, err
	}
	secrets, err := readBlob(git, req.Revision, SecretsPath, MaxSecretsBytes)
	if err != nil {
		return nil, err
	}
	m, err := parseManifest(manifestBytes, req.FactoryID)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(secrets)
	if hex.EncodeToString(sum[:]) != m.SecretsSHA256 {
		return nil, ErrDigest
	}
	return &Verified{Revision: req.Revision, Manifest: m, Secrets: secrets}, nil
}

// checkFetched classifies what a fetch that returned fetchErr left under repo, walking it without following symlinks.
// It returns ErrFetchBound when the regular files sum past MaxFetchTotalBytes, when the walk passes maxFetchEntries,
// or when the fetch failed with a file at MaxFetchFileBytes, where the limit stops a write; otherwise it fails closed
// with ErrFetch when the walk cannot finish or the fetch failed.
func checkFetched(repo string, fetchErr error) error {
	var total, largest int64
	entries := 0
	walkErr := filepath.WalkDir(repo, func(path string, _ fs.DirEntry, err error) error {
		if entries++; err != nil || entries > maxFetchEntries {
			return cmp.Or(err, fs.SkipAll)
		}
		fi, err := os.Lstat(path)
		if err == nil && fi.Mode().IsRegular() {
			total, largest = total+fi.Size(), max(largest, fi.Size())
		}
		return err
	})
	switch {
	case total > MaxFetchTotalBytes || entries > maxFetchEntries || fetchErr != nil && largest >= MaxFetchFileBytes:
		return ErrFetchBound
	case walkErr != nil:
		return fmt.Errorf("%w: fetched size unreadable", ErrFetch)
	case fetchErr != nil:
		return fmt.Errorf("%w: remote or revision unavailable", ErrFetch)
	}
	return nil
}

// readBlob reads rev:path only after git reports its size as at most limit bytes.
func readBlob(git func(...string) ([]byte, error), rev, path string, limit int64) ([]byte, error) {
	out, err := git("cat-file", "-s", rev+":"+path)
	size, perr := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil || perr != nil {
		return nil, fmt.Errorf("%w: file unreadable", ErrFetch)
	}
	if size > limit {
		return nil, fmt.Errorf("%w: %s", ErrTooLarge, path)
	}
	data, err := git("cat-file", "blob", rev+":"+path)
	if err != nil || int64(len(data)) != size {
		return nil, fmt.Errorf("%w: file unreadable", ErrFetch)
	}
	return data, nil
}

// checkTree admits only the three top-level regular, non-executable files of
// the fixed layout, and requires the manifest and secrets file.
func checkTree(listing []byte) error {
	allowed := map[string]bool{ManifestPath: false, SecretsPath: false, ReadmePath: false}
	for _, rec := range strings.Split(strings.TrimSuffix(string(listing), "\x00"), "\x00") {
		meta, name, ok := strings.Cut(rec, "\t")
		if _, known := allowed[name]; !ok || !known {
			return fmt.Errorf("%w: entry not in the allowlist", ErrTree)
		}
		if !strings.HasPrefix(meta, "100644 blob ") {
			return fmt.Errorf("%w: entry is not a regular non-executable file", ErrTree)
		}
		allowed[name] = true
	}
	if !allowed[ManifestPath] || !allowed[SecretsPath] {
		return fmt.Errorf("%w: %s and %s are required", ErrTree, ManifestPath, SecretsPath)
	}
	return nil
}

// manifestKeys are the member names parseManifest accepts, spelled exactly (see secretKeys).
var manifestKeys = map[string]bool{"schema": true, "factory_id": true, "secrets_path": true, "secrets_sha256": true,
	"required_secrets": true, "id": true, "generation": true, "secret_schema": true, "release": true, "storage": true, "endpoint": true, "bucket": true, "region": true}

func parseManifest(data []byte, factoryID string) (Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if strictMembers(json.NewDecoder(bytes.NewReader(data)), manifestKeys) != nil || dec.Decode(&m) != nil || dec.Decode(&struct{}{}) != io.EOF {
		return Manifest{}, fmt.Errorf("%w: not exactly one object of known, unique, exactly spelled, non-null fields", ErrManifest)
	}
	switch {
	case m.Schema != ManifestSchema:
		return Manifest{}, fmt.Errorf("%w: unsupported schema", ErrManifest)
	case factoryID == "" || m.FactoryID != factoryID:
		return Manifest{}, fmt.Errorf("%w: factory identity mismatch", ErrManifest)
	case m.SecretsPath != SecretsPath:
		return Manifest{}, fmt.Errorf("%w: secrets_path must be %s", ErrManifest, SecretsPath)
	case !digest.MatchString(m.SecretsSHA256):
		return Manifest{}, fmt.Errorf("%w: secrets_sha256 must be 64 lowercase hex", ErrManifest)
	case m.SecretSchema == "":
		return Manifest{}, fmt.Errorf("%w: secret_schema is required", ErrManifest)
	case !digest.MatchString(m.Release):
		return Manifest{}, fmt.Errorf("%w: release must be the 64 lowercase hex of a release's manifest", ErrManifest)
	case !endpoint.MatchString(m.Storage.Endpoint) || !label.MatchString(m.Storage.Bucket) || !label.MatchString(m.Storage.Region):
		return Manifest{}, fmt.Errorf("%w: storage must have an https endpoint with no path, a bucket and a region", ErrManifest)
	case len(m.RequiredSecrets) == 0:
		return Manifest{}, fmt.Errorf("%w: required_secrets must name at least one secret", ErrManifest)
	}
	ids := map[string]bool{}
	for _, r := range m.RequiredSecrets {
		if r.ID == "" || r.Generation < 1 || ids[r.ID] {
			return Manifest{}, fmt.Errorf("%w: each required secret needs a unique id and generation >= 1", ErrManifest)
		}
		ids[r.ID] = true
	}
	return m, nil
}
