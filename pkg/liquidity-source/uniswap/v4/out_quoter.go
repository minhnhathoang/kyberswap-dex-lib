package uniswapv4

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"

	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
)

// OutQuoter quotes amounts of one pool state as CalcAmountOut does, with the v3 swap of the pool's
// own state quoted by the v3 out-quoter, which runs the swap loop once per direction. Hooks run per
// amount as in CalcAmountOut; a swap at a fee a hook set is quoted by CalcAmountOut's own v3 call.
type OutQuoter struct {
	p *PoolSimulator
	// in, out and q are the v3 out-quoter of the last direction the v3 swap was quoted in.
	in, out string
	q       pool.IOutQuoter
}

var _ = pool.RegisterOutQuoter((*PoolSimulator).newOutQuoter)

func (p *PoolSimulator) newOutQuoter(_, _ string) pool.IOutQuoter {
	if p.PoolSimulator == nil {
		return nil
	}
	return &OutQuoter{p: p}
}

func (q *OutQuoter) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	return q.p.calcAmountOut(param, q.inner)
}

func (q *OutQuoter) inner(sim *uniswapv3.PoolSimulator, param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult,
	error) {
	if sim != q.p.PoolSimulator {
		return sim.CalcAmountOut(param)
	}
	if q.q == nil || q.in != param.TokenAmountIn.Token || q.out != param.TokenOut {
		q.in, q.out = param.TokenAmountIn.Token, param.TokenOut
		q.q = pool.NewOutQuoter(sim, q.in, q.out)
	}
	if q.q == nil {
		return sim.CalcAmountOut(param)
	}
	return q.q.CalcAmountOut(param)
}
