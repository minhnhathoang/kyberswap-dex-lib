package bin

import (
	"math/big"
	"slices"
	"sort"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// maxOutQuoterMarks bounds the bins an out-quoter walks ahead of its quotes.
const maxOutQuoterMarks = 1 << 12

// OutQuoter quotes amounts of one pool state in one direction as CalcAmountOut does, walking the bins once
// instead of once per amount. A swap takes all of each bin it passes but the last, and what it takes of a
// bin it takes all of depends on the bin alone. So the walk marks where a swap stands after each bin it
// takes all of, and a quote resumes CalcAmountOut's walk from the last mark its amount reaches, with what
// that mark took. A quote's result is CalcAmountOut's, unit for unit; its reserve changes for the bins
// before that mark are shared by the quotes that pass them.
type OutQuoter struct {
	p                    *PoolSimulator
	indexIn, indexOut    int
	walked               bool
	protocolFee, swapFee *uint256.Int
	marks                []binMark // after the bins a swap takes all of, by amount taken
}

// binMark is where a swap stands once it has taken all of the bin id and those before it: taken is the
// amount in that took them.
type binMark struct {
	id                 uint32
	taken              uint256.Int
	amountsUnspecified uint256.Int
	pFee               *uint256.Int
	binsReserveChanges []binReserveChanges
}

var _ = pool.RegisterOutQuoter((*PoolSimulator).newOutQuoter)

func (p *PoolSimulator) newOutQuoter(in, out string) pool.IOutQuoter {
	return &OutQuoter{p: p, indexIn: p.GetTokenIndex(in), indexOut: p.GetTokenIndex(out)}
}

func (q *OutQuoter) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	p := q.p
	tokenIn, tokenOut := params.TokenAmountIn, params.TokenOut
	indexIn, indexOut := p.GetTokenIndex(tokenIn.Token), p.GetTokenIndex(tokenOut)
	if indexIn != q.indexIn || indexOut != q.indexOut || indexIn < 0 || indexOut < 0 || p.activeId == 0 {
		return p.CalcAmountOut(params)
	}

	amountIn := tokenIn.Amount
	if p.isNative[indexIn] {
		amountIn = valueobject.UnwrapNativeAmount(p.chainID, amountIn)
	}
	res, err := q.swap(indexIn == 0, amountIn)
	if err != nil {
		return nil, err
	}

	amountOut := res.Amount.ToBig()
	if p.isNative[indexOut] {
		amountOut = valueobject.WrapNativeAmount(p.chainID, amountOut)
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: amountOut,
		},
		RemainingTokenAmountIn: &pool.TokenAmount{
			Token:  tokenIn.Token,
			Amount: bignumber.ZeroBI,
		},
		Fee: &pool.TokenAmount{
			Token:  tokenIn.Token,
			Amount: res.Fee.ToBig(),
		},
		Gas: p.gas(),
		SwapInfo: SwapInfo{
			NewActiveID:        res.NewActiveID,
			BinsReserveChanges: res.BinsReserveChanges,
		},
	}, nil
}

func (q *OutQuoter) swap(swapForY bool, amountIn *big.Int) (*swapResult, error) {
	p := q.p
	protocolFee, swapFee, amountsLeft, err := p.swapStart(true, swapForY, amountIn)
	if err != nil {
		return nil, err
	}
	if !q.walked {
		q.walk(swapForY, protocolFee, swapFee)
	}
	// The last mark whose bins this amount takes all of.
	k := sort.Search(len(q.marks), func(i int) bool { return q.marks[i].taken.Gt(amountsLeft) }) - 1
	if k < 0 {
		return p.swapFrom(true, swapForY, protocolFee, swapFee, &swapState{id: p.activeId, amountsLeft: amountsLeft}, false)
	}
	m := &q.marks[k]
	st := &swapState{
		id:                 m.id,
		amountsLeft:        amountsLeft.Sub(amountsLeft, &m.taken),
		amountsUnspecified: m.amountsUnspecified,
		pFee:               m.pFee,
		binsReserveChanges: slices.Clip(m.binsReserveChanges),
	}
	return p.swapFrom(true, swapForY, protocolFee, swapFee, st, true)
}

// walk swaps as much as there is through the bins, marking where the swap stands after each bin it takes
// all of, until a bin fails or the bins run out.
func (q *OutQuoter) walk(swapForY bool, protocolFee, swapFee *uint256.Int) {
	q.walked = true
	p := q.p
	var maxIn uint256.Int
	maxIn.SetAllOne()
	st := &swapState{id: p.activeId, amountsLeft: new(uint256.Int).Set(&maxIn)}
	defer func() { _ = recover() }() // a bin that panics ends the marks; quotes past it panic as CalcAmountOut does
	for len(q.marks) < maxOutQuoterMarks {
		bin, err := GetBinById(p.bins, st.id)
		if err != nil {
			return
		}
		if !bin.IsEmpty(!swapForY) {
			if err = p.swapBin(true, swapForY, protocolFee, swapFee, &bin, st); err != nil {
				return
			}
			m := binMark{
				id:                 st.id,
				amountsUnspecified: st.amountsUnspecified,
				pFee:               st.pFee,
				binsReserveChanges: slices.Clip(st.binsReserveChanges),
			}
			m.taken.Sub(&maxIn, st.amountsLeft)
			q.marks = append(q.marks, m)
		}
		if st.id, err = GetNextNonEmptyBin(swapForY, p.bins, st.id); err != nil {
			return
		}
	}
}
