package plain

import (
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
