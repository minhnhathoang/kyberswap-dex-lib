package uniswapv4

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"

	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
)

// AmtOutQuoter quotes amounts of one pool state as CalcAmtOut does, with the v3 swap of the pool's own
// state quoted by the v3 amount-out quoter, which runs the swap loop once per direction. Taxes and hooks run
// per amount as in CalcAmtOut; a swap at a fee a hook or the protocol fee set is quoted by
// CalcAmtOut's own v3 call.
type AmtOutQuoter struct {
	p *PoolSimulator
	// in, out and q are the v3 amount-out quoter of the last direction the v3 swap was quoted in.
	in, out string
	q       pool.IAmtOutQuoter
}

var _ = pool.RegisterAmtOutQuoter(func(p *PoolSimulator, _, _ string) pool.IAmtOutQuoter {
	if p.PoolSimulator == nil {
		return nil
	}
	return &AmtOutQuoter{p: p}
})

func (q *AmtOutQuoter) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return q.p.calcAmtOutTaxed(param, q.calcAmtOut)
}

func (q *AmtOutQuoter) calcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return q.p.calcAmtOutWith(param, q.inner)
}

func (q *AmtOutQuoter) inner(sim *uniswapv3.PoolSimulator, param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult,
	error) {
	if sim != q.p.PoolSimulator {
		return sim.CalcAmtOut(param)
	}
	if q.q == nil || q.in != param.TokenAmountIn.Token || q.out != param.TokenOut {
		q.in, q.out = param.TokenAmountIn.Token, param.TokenOut
		if r, ok := q.q.(interface {
			Reset(pool.IPoolSim, string, string) bool
		}); !ok || !r.Reset(sim, q.in, q.out) {
			release(q.q)
			q.q = pool.NewAmtOutQuoter(sim, q.in, q.out)
		}
	}
	if q.q == nil {
		return sim.CalcAmtOut(param)
	}
	return q.q.CalcAmtOut(param)
}

// Reset makes q a quoter on sim's current state, keeping its v3 quoter's memory: for a caller that drops quoters
// and builds new ones for the same pool type. It returns false, and leaves q as it was, when sim is not of q's
// pool type or has no v3 pool.
func (q *AmtOutQuoter) Reset(sim pool.IPoolSim, _, _ string) bool {
	p, ok := sim.(*PoolSimulator)
	if !ok || p == nil || p.PoolSimulator == nil {
		return false
	}
	q.p = p
	q.in, q.out = "", "" // the v3 quoter is reset for p's v3 pool on the next quote
	return true
}

// Release hands the v3 quoter's memory back for later quoters. q must not be used after.
func (q *AmtOutQuoter) Release() {
	release(q.q)
	q.q, q.p = nil, nil
}

// release releases q if it can be released.
func release(q pool.IAmtOutQuoter) {
	if r, ok := q.(interface{ Release() }); ok {
		r.Release()
	}
}
