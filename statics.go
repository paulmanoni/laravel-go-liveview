package live

import (
	"hash/maphash"
	"slices"
	"strings"
	"sync"
)

var seed = maphash.MakeSeed()

func hashStr(s string) uint64 { return maphash.String(seed, s) }

// staticTable numbers every distinct statics list once per process, so a
// connection holds which ids it was sent, not the strings.
type staticTable struct {
	mu   sync.RWMutex
	byH  map[uint64][]int
	list [][]string
}

func hashStatics(s []string) uint64 {
	var h maphash.Hash
	h.SetSeed(seed)
	for _, x := range s {
		h.WriteString(x)
		h.WriteByte(0)
	}
	return h.Sum64()
}

func (t *staticTable) lookup(h uint64, s []string) (int, bool) {
	for _, id := range t.byH[h] {
		if slices.Equal(t.list[id], s) {
			return id, true
		}
	}
	return 0, false
}

// id is s's id, numbering s if it is new.
func (t *staticTable) id(s []string) int {
	h := hashStatics(s)
	t.mu.RLock()
	id, ok := t.lookup(h, s)
	t.mu.RUnlock()
	if ok {
		return id
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if id, ok := t.lookup(h, s); ok {
		return id
	}
	if t.byH == nil {
		t.byH = map[uint64][]int{}
	}
	// The strings are cut from a whole render: copy them, or the table
	// would keep every render they came from.
	own := make([]string, len(s))
	for i, x := range s {
		own[i] = strings.Clone(x)
	}
	id = len(t.list)
	t.list = append(t.list, own)
	t.byH[h] = append(t.byH[h], id)
	return id
}

func (t *staticTable) get(id int) []string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.list[id]
}
