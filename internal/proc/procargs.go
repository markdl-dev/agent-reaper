package proc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
)

// ProcArgs is the parsed content of a darwin kern.procargs2 buffer.
type ProcArgs struct {
	Executable string
	Argv       []string
	EnvKeys    []string
	EnvIDs     map[string]string // values only for AllowlistedEnvValues
}

// ParseProcArgs2 parses the darwin kern.procargs2 layout:
// int32 argc, exec path, NUL padding, argc argv strings, env strings, ...
// Environment values outside AllowlistedEnvValues are discarded immediately.
func ParseProcArgs2(buf []byte) (*ProcArgs, error) {
	if len(buf) < 4 {
		return nil, errors.New("procargs2 buffer too short")
	}
	argc := int(binary.LittleEndian.Uint32(buf[:4]))
	rest := buf[4:]
	i := bytes.IndexByte(rest, 0)
	if i < 0 {
		return nil, errors.New("procargs2: unterminated executable path")
	}
	out := &ProcArgs{Executable: string(rest[:i]), EnvIDs: map[string]string{}}
	rest = rest[i:]
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}
	if argc < 0 || argc > 1<<16 {
		return nil, errors.New("procargs2: implausible argc")
	}
	for n := 0; n < argc; n++ {
		j := bytes.IndexByte(rest, 0)
		if j < 0 {
			return nil, errors.New("procargs2: buffer ends before all arguments")
		}
		out.Argv = append(out.Argv, string(rest[:j]))
		rest = rest[j+1:]
	}
	for len(rest) > 0 {
		j := bytes.IndexByte(rest, 0)
		if j == 0 {
			break // end of environment block
		}
		var entry []byte
		if j < 0 {
			entry, rest = rest, nil
		} else {
			entry, rest = rest[:j], rest[j+1:]
		}
		key, val, ok := strings.Cut(string(entry), "=")
		if !ok || key == "" {
			continue
		}
		out.EnvKeys = append(out.EnvKeys, key)
		if AllowlistedEnvValues[key] {
			out.EnvIDs[key] = val
		}
	}
	return out, nil
}
