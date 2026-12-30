package store

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnImageIsCheckedAndNeverWritten(t *testing.T) {
	d, path := opened(t)
	must(t, d, change(1))
	must(t, d, change(2))
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	good, _ := os.ReadFile(path)
	os.WriteFile(path+"-wal", nil, 0o600) // what a killed check may leave
	v, err := OpenImage(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if v.Factory() != testFactory || v.Sequence() != 2 {
		t.Errorf("Factory %s at %d", v.Factory(), v.Sequence())
	}
	if _, err := v.db.Exec("DELETE FROM factory_identity"); err == nil {
		t.Error("an image was written")
	}
	err = v.Close()
	left, _ := filepath.Glob(filepath.Dir(path) + "/*")
	if after, _ := os.ReadFile(path); err != nil || !bytes.Equal(after, good) || len(left) != 1 || v.db.Ping() == nil {
		t.Errorf("after a look: %v, %q", err, left)
	}
}

func TestAnImageWithAnyFaultIsRefused(t *testing.T) {
	refused := func(p profile, path, want string) {
		t.Helper()
		before, _ := os.ReadFile(path)
		if _, err := p.openImage(ctx, path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("opening an image gives %v, want a refusal containing %q", err, want)
		}
		if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
			t.Errorf("opening changed the image (refusal %q)", want)
		}
	}
	p := approvedProfile(t)
	for damage, says := range map[string]string{
		"INSERT INTO application_transaction VALUES (1, 'cmd_1')":                               "1 rows name others",
		"PRAGMA ignore_check_constraints = ON; UPDATE factory_identity SET id = 'x'":            "integrity check: CHECK",
		"UPDATE schema_migration SET checksum = replace(checksum, substr(checksum, 1, 1), 'e')": "checksum",
		"DELETE FROM factory_identity":                                                          "names no Factory",
		"PRAGMA journal_mode = DELETE":                                                          "journal_mode answers delete",
	} {
		refused(p, made(t, damage), says)
	}
	path := made(t, "")
	for _, beside := range []string{path + "-wal", path + "-journal"} {
		os.WriteFile(beside, []byte("x"), 0o600)
		refused(p, path, beside+" is beside it")
		os.Remove(beside)
	}
	refused(p, path+"/x", "not a directory")
	refused(p, path+"2", "unable to open")
	p.driver = "v0"
	refused(p, path, "not v0")
}
