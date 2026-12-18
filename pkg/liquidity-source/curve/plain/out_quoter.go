package plain

import (
	"slices"
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// OutQuoter quotes amounts of one pool state as CalcAmountOut does, with D of the reserves solved once
// instead of once per amount. D depends only on the reserves and A, so a quote's result is
// CalcAmountOut's, unit for unit. While A is ramping it changes with time, so quotes then solve for D
// as CalcAmountOut does.
type OutQuoter struct {
	p *PoolSimulator
	// D was solved (done): d is it, err why solving failed, or panicked that solving panicked.
	done, panicked bool
	d              uint256.Int
	err            error
}

var _ = pool.RegisterOutQuoter((*PoolSimulator).newOutQuoter)

func (t *PoolSimulator) newOutQuoter(_, _ string) pool.IOutQuoter {
	return &OutQuoter{p: t}
}

func (q *OutQuoter) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	t := q.p
	// getY solves for D only for two coins of the pool that differ, after nothing before it failed; for
	// anything else, and while A ramps, CalcAmountOut's own path. Once A stops ramping, _A() is FutureA
	// from then on, so the D solved here is the one getY would solve.
	from, to := t.Info.GetTokenIndex(param.TokenAmountIn.Token), t.Info.GetTokenIndex(param.TokenOut)
	if param.TokenAmountIn.Amount == nil || from < 0 || to < 0 || from == to ||
		from >= len(t.extra.RateMultipliers) || to >= len(t.extra.RateMultipliers) ||
		t.extra.FutureA == nil || t.extra.FutureATime > time.Now().Unix() {
		return t.calcAmountOut(param, nil)
	}
	if !q.done {
		q.solve()
	}
	switch {
	case q.panicked:
		return t.calcAmountOut(param, nil) // it panics where it would
	case q.err != nil:
		return nil, q.err
	}
	return t.calcAmountOut(param, &q.d)
}

func (q *OutQuoter) solve() {
	q.done, q.panicked = true, true
	t := q.p
	q.err = t.getD(xpMem(t.extra.RateMultipliers, t.reserves), t.extra.FutureA, &q.d)
	q.panicked = false
}

// dMemoSize bounds the invariants a memo keeps. That of the pool's own reserves, which every quote solves
// again, is among the first ones in; invariants of balances after a deposit or withdrawal differ per amount
// and are kept only while there is room.
const dMemoSize = 8

// dMemo keeps solveD's results by its arguments. For an xp with no zero coin solveD sets D whatever D held
// before, and depends on nothing but xp, a and the pool's constants, so a kept result is the one it would
// give. With a zero coin it returns before touching D, and so goes uncached.
type dMemo struct {
	entries []dEntry
}

type dEntry struct {
	a   uint256.Int
	xp  []uint256.Int
	d   uint256.Int
	err error
}

func (m *dMemo) getD(t *PoolSimulator, xp []uint256.Int, a *uint256.Int, D *uint256.Int) error {
	for i := range xp {
		if xp[i].IsZero() {
			return t.solveD(xp, a, D)
		}
	}
next:
	for i := range m.entries {
		e := &m.entries[i]
		if !e.a.Eq(a) || len(e.xp) != len(xp) {
			continue
		}
		for j := range xp {
			if !e.xp[j].Eq(&xp[j]) {
				continue next
			}
		}
		D.Set(&e.d)
		return e.err
	}
	err := t.solveD(xp, a, D)
	if len(m.entries) < dMemoSize {
		m.entries = append(m.entries, dEntry{a: *a, xp: slices.Clone(xp), d: *D, err: err})
	}
	return err
}

// QuoteCopy is a copy of the pool that keeps the invariants it solves, for quoting one pool state many
// times, as a meta pool's out-quoter does with its base pool. Like an out-quoter it must not be used once
// the pool's state changes, nor by two goroutines at once.
func (t *PoolSimulator) QuoteCopy() pool.IPoolSimulator {
	c := *t
	c.dMemo = &dMemo{}
	return &c
}
