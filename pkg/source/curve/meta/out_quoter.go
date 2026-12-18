package meta

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// dMemoSize bounds the invariants a memo keeps: every quote solves that of the pool's own reserves again.
const dMemoSize = 4

// dMemo keeps solveD's results by its arguments. solveD depends on nothing but xp, a and the pool's
// constants, so a kept result is the one it would give.
type dMemo struct {
	entries []dEntry
}

type dEntry struct {
	a   uint256.Int
	xp  []uint256.Int
	d   *uint256.Int // nil when err is not
	err error
}

func (m *dMemo) getD(t *PoolSimulator, xp []*uint256.Int, a *uint256.Int) (*uint256.Int, error) {
	for _, x := range xp {
		if x == nil {
			return t.solveD(xp, a)
		}
	}
next:
	for i := range m.entries {
		e := &m.entries[i]
		if !e.a.Eq(a) || len(e.xp) != len(xp) {
			continue
		}
		for j := range xp {
			if !e.xp[j].Eq(xp[j]) {
				continue next
			}
		}
		if e.d == nil {
			return nil, e.err
		}
		return new(uint256.Int).Set(e.d), e.err // a copy: callers may change what they get
	}
	d, err := t.solveD(xp, a)
	if len(m.entries) < dMemoSize {
		e := dEntry{a: *a, xp: make([]uint256.Int, len(xp)), err: err}
		for j, x := range xp {
			e.xp[j] = *x
		}
		if d != nil {
			e.d = new(uint256.Int).Set(d)
		}
		m.entries = append(m.entries, e)
	}
	return d, err
}

// quoteCopier is a base pool that gives a copy of itself which keeps what it solves, for quoting one
// pool state many times.
type quoteCopier interface {
	QuoteCopy() pool.IPoolSimulator
}

// OutQuoter quotes amounts of one pool state as CalcAmountOut does, with the invariants of the pool's own
// reserves, and of its base pool's when the base pool can keep them, solved once instead of once per
// amount. A quote's result is CalcAmountOut's, unit for unit.
type OutQuoter struct {
	p *PoolSimulator // a copy of the pool that keeps its invariants in a memo
}

var _ = pool.RegisterOutQuoter((*PoolSimulator).newOutQuoter)

func (t *PoolSimulator) newOutQuoter(_, _ string) pool.IOutQuoter {
	p := *t
	p.dMemo = &dMemo{}
	if c, ok := t.basePool.(quoteCopier); ok {
		if b, ok := c.QuoteCopy().(ICurveBasePool); ok {
			p.basePool = b
		}
	}
	return &OutQuoter{p: &p}
}

func (q *OutQuoter) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	return q.p.CalcAmountOut(param)
}
