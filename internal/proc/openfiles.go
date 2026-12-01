package proc

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
)

// lsofCounter counts numeric file descriptors per pid from `lsof -F f`
// output, line by line, so its memory does not grow with the number of
// descriptors (a leaking process can have very many). It is an io.Writer.
type lsofCounter struct {
	res     map[int]int
	cur     int
	partial []byte
	skip    bool // the current line exceeded maxLsofLine and is ignored
}

const maxLsofLine = 4096

func newLsofCounter() *lsofCounter { return &lsofCounter{res: map[int]int{}, cur: -1} }

func (c *lsofCounter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			if !c.skip {
				if len(c.partial)+len(p) > maxLsofLine {
					c.skip, c.partial = true, c.partial[:0]
				} else {
					c.partial = append(c.partial, p...)
				}
			}
			break
		}
		if !c.skip && len(c.partial)+i <= maxLsofLine {
			c.line(string(append(c.partial, p[:i]...)))
		}
		c.partial, c.skip = c.partial[:0], false
		p = p[i+1:]
	}
	return n, nil
}

// flush processes a final line without a newline.
func (c *lsofCounter) flush() map[int]int {
	if !c.skip && len(c.partial) > 0 {
		c.line(string(c.partial))
	}
	c.partial = c.partial[:0]
	return c.res
}

func (c *lsofCounter) line(line string) {
	if line == "" {
		return
	}
	switch line[0] {
	case 'p':
		pid, err := strconv.Atoi(line[1:])
		if err != nil || pid <= 0 {
			c.cur = -1
			return
		}
		c.cur = pid
		c.res[pid] += 0
	case 'f':
		if c.cur < 0 {
			return
		}
		if _, err := strconv.Atoi(line[1:]); err == nil {
			c.res[c.cur]++
		}
	}
}

// parseLsofF parses `lsof -F f` output into pid → number of numeric file
// descriptors. Pids absent from the result are unobservable.
func parseLsofF(out []byte) map[int]int {
	c := newLsofCounter()
	_, _ = c.Write(out)
	return c.flush()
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
