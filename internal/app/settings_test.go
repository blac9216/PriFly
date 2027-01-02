package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const good = `{"dir": "/d", "owner_socket": "/o", "work_socket": "/w", "owner_user": 7, "owner_actor": "b", "storage": "https://s", "bucket": "u", "region": "r", "key_file": "/k", "short": "/x", "actor": "act_0000000000000000000000000000000c", "litestream": "/l", "actors": {"8": "a"}}`

func TestSettings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	if _, err := Read(file); err == nil {
		t.Error("it reads what isn't there")
	}
	cases := map[string]string{good: "", strings.Replace(good, "actors", "actorz", 1): `unknown field "actorz"`, "{": "unexpected EOF", good + " {}": "more follows", good + "]": "more follows"}
	for name, value := range map[string]string{"dir": `"/d"`, "owner_socket": `"/o"`, "work_socket": `"/w"`, "owner_user": "7", "owner_actor": `"b"`, "storage": `"https://s"`, "bucket": `"u"`, "region": `"r"`, "key_file": `"/k"`, "short": `"/x"`, "actor": `"act_0000000000000000000000000000000c"`, "litestream": `"/l"`} {
		cases[strings.Replace(good, `"`+name+`": `+value+", ", "", 1)] = name + " is missing"
		cases[strings.Replace(good, value, "null", 1)] = name + " is missing"
		if strings.HasPrefix(value, `"/`) {
			cases[strings.Replace(good, value, `"./x"`, 1)] = name + " has to begin with /"
		}
	}
	cases[strings.Replace(good, `"b"`, `""`, 1)] = "owner_actor is missing"
	cases[strings.Replace(good, "act_0", "act_", 1)], cases[strings.Replace(good, "act_", "xact_", 1)], cases[strings.Replace(good, `c", "lit`, `cc", "lit`, 1)] = "actor has to be", "actor has to be", "actor has to be"
	cases[strings.Replace(good, "/x", "/"+strings.Repeat("x", 86), 1)], cases[strings.Replace(good, "/x", "/"+strings.Repeat("x", 87), 1)] = "", "short has 88 bytes"
	for _, address := range []string{"http://s", "https:s", "https://", "https:///x", "https://:443", "https://?a", "https://a b"} {
		cases[strings.Replace(good, "https://s", address, 1)] = "has to begin with https://, and name a host"
	}
	for text, want := range cases {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Read(file)
		if want != "" && (err == nil || !strings.Contains(err.Error(), want)) || want == "" && (err != nil || s.Dir != "/d" || s.User != 7 || s.Actors[8] != "a" || s.Storage != "https://s") {
			t.Errorf("%s: %+v, %v", text, s, err)
		}
	}
}
