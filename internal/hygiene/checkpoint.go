package hygiene

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"math"
	"sort"
)

// Each level holds one page of siblings. Only the current branch needs
// ancestors. No component of a filesystem path crosses the wire as text.
const (
	pageDirs      = 32
	maxNames      = 2000000
	maxRanges     = 524288 // divided among roots
	MaxCheckpoint = 13 << 20
)

type component struct {
	Hash [16]byte
	Ino  uint64
}

type position struct {
	Component    component
	Stamp, Names [32]byte
	Offset       uint32
	EOF          bool
}

type frame struct {
	position
	queue []component
}

type totals struct {
	Entries   int64 `json:"entries"`
	Files     int64 `json:"files"`
	Logical   int64 `json:"logical_bytes"`
	Allocated int64 `json:"allocated_bytes"`
	Skipped   int64 `json:"skipped"`
}

type progress struct {
	Root             [32]byte
	Started          int64
	Totals           totals
	Digest, Previous [32]byte
}

type cursor struct {
	progress
	stack  []frame
	ranges []inodeRange
}

type checkpoint struct {
	Scope [32]byte
	Next  uint8
	Roots []cursor
}

var errInvalidSlice = errors.New("invalid incremental scope or checkpoint")

// Fixed-width records keep decoding costs independent of nesting or
// caller-supplied sizes. The checksum detects copying errors only.
func (p checkpoint) encode() string {
	var b bytes.Buffer
	put := func(v any) { _ = binary.Write(&b, binary.BigEndian, v) }
	put(p.Scope)
	put(p.Next)
	for _, c := range p.Roots {
		put(c.progress)
		put(uint8(len(c.stack)))
		for _, f := range c.stack {
			put(f.position)
			put(uint8(len(f.queue)))
			put(f.queue)
		}
		put(uint32(len(c.ranges)))
		for _, span := range c.ranges {
			var buf [16]byte
			binary.BigEndian.PutUint64(buf[:8], span.first)
			binary.BigEndian.PutUint64(buf[8:], span.last)
			b.Write(buf[:])
		}
	}
	sum := sha256.Sum256(b.Bytes())
	b.Write(sum[:])
	return base64.RawURLEncoding.EncodeToString(b.Bytes())
}

func (p *checkpoint) decode(token string, depth int) bool {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(raw) <= 32 || base64.RawURLEncoding.EncodedLen(len(raw)) != len(token) {
		return false
	}
	body := raw[:len(raw)-32]
	sum := sha256.Sum256(body)
	if !bytes.Equal(sum[:], raw[len(body):]) {
		return false
	}
	b := bytes.NewReader(body)
	get := func(v any) bool { return binary.Read(b, binary.BigEndian, v) == nil }
	var scope [32]byte
	if !get(&scope) || scope != p.Scope || !get(&p.Next) || int(p.Next) >= len(p.Roots) {
		return false
	}
	for i := range p.Roots {
		c := &p.Roots[i]
		var levels uint8
		if !get(&c.progress) || !get(&levels) || int(levels) > depth {
			return false
		}
		t := c.Totals
		if t.Entries < 0 || t.Entries > math.MaxInt64/2 || t.Files < 0 || t.Files > t.Entries ||
			t.Logical < 0 || t.Allocated < 0 || t.Skipped < 0 || t.Skipped > math.MaxInt64/2 ||
			c.Started < 0 || c.Started == 0 && (levels != 0 || t != (totals{})) ||
			c.Started != 0 && c.Root == ([32]byte{}) {
			return false
		}
		c.stack = make([]frame, levels)
		for j := range c.stack {
			f := &c.stack[j]
			var n uint8
			if !get(&f.position) || f.Offset > maxNames || !get(&n) || n > pageDirs ||
				j == int(levels)-1 && (n != 0 || f.EOF) ||
				j == depth-1 && n != 0 || j == 0 && f.Component != (component{}) {
				return false
			}
			f.queue = make([]component, n)
			if !get(f.queue) {
				return false
			}
		}
		var count uint32
		if !get(&count) || int64(count) > t.Files || int(count) > maxRanges/len(p.Roots) || int(count)*16 > b.Len() {
			return false
		}
		c.ranges = make([]inodeRange, count)
		remaining := uint64(t.Files)
		for j := range c.ranges {
			var buf [16]byte
			_, _ = b.Read(buf[:])
			span := inodeRange{binary.BigEndian.Uint64(buf[:8]), binary.BigEndian.Uint64(buf[8:])}
			if span.first > span.last || j > 0 && c.ranges[j-1].last >= span.first {
				return false
			}
			// Check the difference before adding one for the inclusive end.
			if span.last-span.first >= remaining {
				return false
			}
			remaining -= span.last - span.first + 1
			c.ranges[j] = span
		}
		if remaining != 0 {
			return false
		}
	}
	return b.Len() == 0
}

// Keep exact inode membership across moves, aliases and hard links.
// Merge adjacent inode numbers once per slice, never once per lookup.
type inodeRange struct{ first, last uint64 }

func (c *cursor) contains(id uint64) bool {
	i := sort.Search(len(c.ranges), func(i int) bool { return c.ranges[i].last >= id })
	return i < len(c.ranges) && c.ranges[i].first <= id
}

func (c *cursor) merge(ids map[uint64]bool) {
	if len(ids) == 0 {
		return
	}
	add := make([]uint64, 0, len(ids))
	for id := range ids {
		add = append(add, id)
	}
	sort.Slice(add, func(i, j int) bool { return add[i] < add[j] })
	all := make([]inodeRange, 0, len(c.ranges)+len(add))
	old := c.ranges
	for len(old)+len(add) > 0 {
		var next inodeRange
		if len(add) == 0 || len(old) > 0 && old[0].first < add[0] {
			next, old = old[0], old[1:]
		} else {
			next, add = inodeRange{add[0], add[0]}, add[1:]
		}
		if n := len(all); n > 0 && all[n-1].last+1 == next.first {
			all[n-1].last = next.last
		} else {
			all = append(all, next)
		}
	}
	c.ranges = all
}
