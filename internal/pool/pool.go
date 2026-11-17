// Package pool хранит переиспользуемые объекты одного типа и сбрасывает их перед возвратом в пул.
package pool

import "sync"

// Resetter умеет сбрасывать своё состояние перед повторным использованием.
type Resetter interface {
	// Reset возвращает объект к начальному состоянию.
	Reset()
}

// Pool хранит объекты типа T и безопасен для конкурентного вызова.
type Pool[T Resetter] struct {
	items sync.Pool
}

// New создаёт пул, newFn вызывается для пустого пула и может быть nil.
func New[T Resetter](newFn func() T) *Pool[T] {
	p := &Pool[T]{}
	if newFn != nil {
		p.items.New = func() any { return newFn() }
	}
	return p
}

// Get возвращает объект из пула или новый от newFn. Без newFn пустой пул отдаёт нулевое значение T.
func (p *Pool[T]) Get() T {
	x, _ := p.items.Get().(T)
	return x
}

// Put сбрасывает x методом Reset и кладёт его в пул. Нулевое значение T передавать нельзя.
func (p *Pool[T]) Put(x T) {
	x.Reset()
	p.items.Put(x)
}
