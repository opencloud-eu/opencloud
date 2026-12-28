package jxl

import "sync"

// lazy is a table built on first use rather than at package initialization,
// so that importing the package costs nothing.
type lazy[T any] struct {
	once  sync.Once
	v     *T
	build func() *T
}

func (l *lazy[T]) get() *T {
	l.once.Do(func() { l.v = l.build() })

	return l.v
}
