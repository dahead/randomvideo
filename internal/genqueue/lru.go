package genqueue

import (
	"container/list"
)

// lruCache is a tiny LRU keyed by an opaque comparable; values are
// `any` so a single implementation serves both the tile cache (strings)
// and the anim cache (*hd.AnimFrames). Callers serialise access via an
// external mutex; keeping the LRU itself lock-free lets put/get stay
// branchless and inlinable.
type lruCache struct {
	cap   int
	items map[any]*list.Element
	order *list.List
}

type lruEntry struct {
	key any
	val any
}

func newLRU(cap int) *lruCache {
	return &lruCache{
		cap:   cap,
		items: make(map[any]*list.Element, cap),
		order: list.New(),
	}
}

func (c *lruCache) get(k any) (any, bool) {
	if e, ok := c.items[k]; ok {
		c.order.MoveToFront(e)
		return e.Value.(*lruEntry).val, true
	}
	return nil, false
}

func (c *lruCache) put(k, v any) {
	if e, ok := c.items[k]; ok {
		c.order.MoveToFront(e)
		e.Value.(*lruEntry).val = v
		return
	}
	e := c.order.PushFront(&lruEntry{key: k, val: v})
	c.items[k] = e
	for c.order.Len() > c.cap {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		c.order.Remove(oldest)
		delete(c.items, oldest.Value.(*lruEntry).key)
	}
}
