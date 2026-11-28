package proc

import (
	"encoding/binary"
	"strings"
	"testing"
)

func buildProcArgs(exe string, argv, env []string) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, uint32(len(argv)))
	b = append(b, exe...)
	b = append(b, 0, 0, 0, 0)
	for _, a := range argv {
		b = append(b, a...)
		b = append(b, 0)
	}
	for _, e := range env {
		b = append(b, e...)
		b = append(b, 0)
	}
	b = append(b, 0, 'a', 'p', 'p', 'l', 'e', '=', 'x', 0)
	return b
}

func TestParseProcArgs2(t *testing.T) {
	buf := buildProcArgs("/usr/bin/node", []string{"node", "/srv/app.js", "--x"},
		[]string{"PATH=/bin", "OPENAI_API_KEY=sk-secret-value", "XPC_SERVICE_NAME=ai.example.gw", "CLAUDECODE=1"})
	pa, err := ParseProcArgs2(buf)
	if err != nil {
		t.Fatal(err)
	}
	if pa.Executable != "/usr/bin/node" || strings.Join(pa.Argv, " ") != "node /srv/app.js --x" {
		t.Fatalf("bad parse: %+v", pa)
	}
	if strings.Join(pa.EnvKeys, ",") != "PATH,OPENAI_API_KEY,XPC_SERVICE_NAME,CLAUDECODE" {
		t.Fatalf("env keys: %v", pa.EnvKeys)
	}
	if len(pa.EnvIDs) != 1 || pa.EnvIDs["XPC_SERVICE_NAME"] != "ai.example.gw" {
		t.Fatalf("env ids must contain only allowlisted values: %v", pa.EnvIDs)
	}
	for _, v := range pa.EnvIDs {
		if strings.Contains(v, "sk-secret") {
			t.Fatal("secret env value retained")
		}
	}
}

func TestParseProcArgs2Malformed(t *testing.T) {
	for _, b := range [][]byte{nil, {1, 0, 0}, {1, 0, 0, 0, 'x'}} {
		if _, err := ParseProcArgs2(b); err == nil {
			t.Errorf("expected error for %v", b)
		}
	}
	// argc larger than the available strings is malformed (fail closed), not a panic
	b := []byte{9, 0, 0, 0}
	b = append(b, "/bin/x\x00a\x00"...)
	if _, err := ParseProcArgs2(b); err == nil {
		t.Error("truncated argument block must be an error")
	}
}
