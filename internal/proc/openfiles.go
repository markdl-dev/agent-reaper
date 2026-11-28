package proc

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strconv"
)

// parseLsofF parses `lsof -F f` output into pid → number of numeric file
// descriptors. Pids absent from the result are unobservable.
func parseLsofF(out []byte) map[int]int {
	res := map[int]int{}
	cur := -1
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		switch line[0] {
		case 'p':
			pid, err := strconv.Atoi(line[1:])
			if err != nil || pid <= 0 {
				cur = -1
				continue
			}
			cur = pid
			res[pid] += 0
		case 'f':
			if cur < 0 {
				continue
			}
			if _, err := strconv.Atoi(line[1:]); err == nil {
				res[cur]++
			}
		}
	}
	return res
}

// procOpenFiles counts /proc/<pid>/fd entries under root; unreadable pids are
// unobservable (absent).
func procOpenFiles(root string, pids []int) map[int]int {
	res := map[int]int{}
	for _, pid := range pids {
		des, err := os.ReadDir(filepath.Join(root, strconv.Itoa(pid), "fd"))
		if err != nil {
			continue
		}
		res[pid] = len(des)
	}
	return res
}
