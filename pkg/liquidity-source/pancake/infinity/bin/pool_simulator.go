package bin

import (
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/KyberNetwork/logger"
	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var (
	defaultGas int64 = 125000
)

type PoolSimulator struct {
	pool.Pool
	hook     Hook
	exchange string

	vault, binPoolManager, permit2, hookAddress common.Address
	parameters                                  string

	isNative         [2]bool
	chainID          valueobject.ChainID
	fee, protocolFee uint32
	hookSwapFee      uint32
	swapFee          *uint256.Int

	bins     []Bin
	activeId uint32
	binStep  uint16
}

var _ = pool.RegisterFactory1(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool, chainID valueobject.ChainID) (*PoolSimulator, error) {
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra); err != nil {
		return nil, fmt.Errorf("failed to unmarshal static extra: %w", err)
	}

	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, fmt.Errorf("failed to unmarshal extra: %w", err)
	}

	hook, ok := GetHook(staticExtra.HooksAddress)
	if !ok && staticExtra.HasSwapPermissions {
		return nil, shared.ErrUnsupportedHook
	}
	exchange := entityPool.Exchange
	if exchange == DexType { // temp fix, won't work for omni-bin morphing into omni-bin-dynamic case
		exchange = strings.Replace(hook.GetExchange(), DexType, entityPool.Exchange, 1)
	}

	return &PoolSimulator{
		Info: pool.PoolInfo{
			Address:  entityPool.Address,
			Exchange: entityPool.Exchange,
			Type:     entityPool.Type,
			Tokens: lo.Map(entityPool.Tokens,
				func(item *entity.PoolToken, index int) string { return item.Address }),
			Reserves: lo.Map(entityPool.Reserves,
				func(item string, index int) *big.Int { return bignumber.NewBig(item) }),
			BlockNumber: entityPool.BlockNumber,
		},
		vault:          staticExtra.VaultAddress,
		binPoolManager: staticExtra.PoolManagerAddress,
		permit2:        staticExtra.Permit2Address,
		hookAddress:    staticExtra.HooksAddress,
		parameters:     staticExtra.Parameters,
		fee:            staticExtra.Fee,
		swapFee:        uint256.NewInt(uint64(entityPool.SwapFee)),
		protocolFee:    extra.ProtocolFee,
		hookSwapFee:    extra.HookSwapFee,
		bins:           extra.Bins,
		hook:           hook,
		exchange:       exchange,
		activeId:       extra.ActiveBinID,
		binStep:        staticExtra.BinStep,
		isNative:       staticExtra.IsNative,
		chainID:        chainID,
	}, nil
}

func (p *PoolSimulator) GetExchange() string {
	return p.exchange
}

func (p *PoolSimulator) swap(exactIn, swapForY bool, amountIn *big.Int) (*swapResult, error) {
	protocolFee, swapFee, amountsLeft, err := p.swapStart(exactIn, swapForY, amountIn)
	if err != nil {
		return nil, err
	}
	return p.swapFrom(exactIn, swapForY, protocolFee, swapFee, &swapState{id: p.activeId, amountsLeft: amountsLeft}, false)
}

// swapState is where a swap stands as it walks the bins.
type swapState struct {
	id                 uint32
	amountsLeft        *uint256.Int
	amountsUnspecified uint256.Int
	pFee               *uint256.Int
	binsReserveChanges []binReserveChanges
}

// swapStart is a swap's fees and the amount it walks the bins with.
func (p *PoolSimulator) swapStart(exactIn, swapForY bool, amountIn *big.Int) (protocolFee, swapFee,
	amountsLeft *uint256.Int, err error) {
	protocolFee = getZeroForOneFee(p.protocolFee)
	if !swapForY {
		protocolFee = getOneForZeroFee(p.protocolFee)
	}

	swapFee = p.swapFee

	amountsLeft, overflow := uint256.FromBig(amountIn)
	if overflow {
		return nil, nil, nil, shared.ErrInvalidAmountIn
	}

	if p.hookSwapFee > 0 {
		// beforeSwap: fee = floor(amount * hookSwapFee / 1e6) of the specified amount, taken
		// by the hook. Exact-in swaps amount - fee, exact-out swaps amount + fee.
		// amount < 2^128 (int128 on-chain) and fee < 2^20, so the product fits in 256 bits.
		var hookFee uint256.Int
		hookFee.SetUint64(uint64(p.hookSwapFee))
		hookFee.Mul(&hookFee, amountsLeft).Div(&hookFee, _PIPS)
		if exactIn {
			amountsLeft.Sub(amountsLeft, &hookFee)
		} else if _, overflow = amountsLeft.AddOverflow(amountsLeft, &hookFee); overflow {
			return nil, nil, nil, shared.ErrInvalidAmountIn
		}
		if amountsLeft.IsZero() {
			return nil, nil, nil, ErrInsufficientAmountUnSpecified
		}
	}
	return protocolFee, swapFee, amountsLeft, nil
}

// swapFrom walks the bins from st: from the bin st.id, or, when done, from after it, as a swap goes on
// once it has swapped through that bin.
func (p *PoolSimulator) swapFrom(exactIn, swapForY bool, protocolFee, swapFee *uint256.Int, st *swapState,
	done bool) (*swapResult, error) {
	var err error
	if done {
		if st.amountsLeft.IsZero() {
			return st.result()
		}
		if st.id, err = GetNextNonEmptyBin(swapForY, p.bins, st.id); err != nil {
			return nil, err
		}
	}
	for {
		bin, err := GetBinById(p.bins, st.id)
		if err != nil {
			return nil, err
		}

		if !bin.IsEmpty(!swapForY) {
			if err = p.swapBin(exactIn, swapForY, protocolFee, swapFee, &bin, st); err != nil {
				return nil, err
			}
		}

		if st.amountsLeft.IsZero() {
			break
		}

		st.id, err = GetNextNonEmptyBin(swapForY, p.bins, st.id)
		if err != nil {
			return nil, err
		}
	}
	return st.result()
}

// swapBin swaps through the bin st.id, which is bin.
func (p *PoolSimulator) swapBin(exactIn, swapForY bool, protocolFee, swapFee *uint256.Int, bin *Bin,
	st *swapState) error {
	var (
		amountsInWithFees, amountsOutOfBin, totalFee *uint256.Int
		err                                          error
	)
	id, amountsLeft := st.id, st.amountsLeft
	if exactIn {
		amountsInWithFees, amountsOutOfBin, totalFee, err = bin.GetAmountsOut(swapFee, p.binStep, swapForY, amountsLeft)
		amountsLeft.Sub(amountsLeft, amountsInWithFees)
		st.amountsUnspecified.Add(&st.amountsUnspecified, amountsOutOfBin)
	} else {
		amountsInWithFees, amountsOutOfBin, totalFee, err = bin.GetAmountsIn(swapFee, p.binStep, swapForY, amountsLeft)
		amountsLeft.Sub(amountsLeft, amountsOutOfBin)
		st.amountsUnspecified.Add(&st.amountsUnspecified, amountsInWithFees)
	}

	if err != nil {
		return err
	}

	if amountsInWithFees.Sign() > 0 {
		st.pFee = getProtocolFeeAmt(totalFee, protocolFee, swapFee)
		if !st.pFee.IsZero() {
			amountsInWithFees.Sub(amountsInWithFees, st.pFee)
		}
	}

	newBin := bin.Clone()
	if swapForY {
		newBin.ReserveX.Sub(newBin.ReserveX, amountsInWithFees)
		newBin.ReserveY.Add(newBin.ReserveY, amountsOutOfBin)
	} else {
		newBin.ReserveX.Add(newBin.ReserveX, amountsOutOfBin)
		newBin.ReserveY.Sub(newBin.ReserveY, amountsInWithFees)
	}

	price, err := getPriceFromID(id, p.binStep)
	if err != nil {
		return err
	}

	liquidity, err := newBin.GetLiquidity(price)
	if err != nil {
		return err
	}

	if liquidity.Gt(_MAX_LIQUIDITY_PER_BIN) {
		return ErrMaxLiquidityPerBin
	}

	st.binsReserveChanges = append(st.binsReserveChanges, newBinReserveChanges(
		id, !swapForY, amountsInWithFees, amountsOutOfBin,
	))
	return nil
}

func (st *swapState) result() (*swapResult, error) {
	if st.amountsUnspecified.IsZero() {
		return nil, ErrInsufficientAmountUnSpecified
	}

	return &swapResult{
		Amount:             &st.amountsUnspecified,
		Fee:                st.pFee,
		NewActiveID:        st.id,
		BinsReserveChanges: st.binsReserveChanges,
	}, nil
}

func (p *PoolSimulator) gas() int64 {
	if p.hookSwapFee > 0 {
		return defaultGas + hookSwapFeeGas
	}
	return defaultGas
}

func (p *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenIn, tokenOut := params.TokenAmountIn, params.TokenOut
	indexIn, indexOut := p.GetTokenIndex(tokenIn.Token), p.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, shared.ErrInvalidToken
	}

	if p.activeId == 0 {
		return nil, shared.ErrUninitializedPool
	}

	amountIn := tokenIn.Amount
	// A native-flagged side trades at native's own decimals on-chain; only Arc's differ (18 vs 6).
	if p.isNative[indexIn] {
		amountIn = valueobject.UnwrapNativeAmount(p.chainID, amountIn)
	}

	res, err := p.swap(true, indexIn == 0, amountIn)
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

func (p *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	tokenIn, tokenOut := params.TokenIn, params.TokenAmountOut
	indexIn, indexOut := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, shared.ErrInvalidToken
	}

	if p.activeId == 0 {
		return nil, shared.ErrUninitializedPool
	}

	amountOut := tokenOut.Amount
	// A native-flagged side trades at native's own decimals on-chain; only Arc's differ (18 vs 6).
	if p.isNative[indexOut] {
		amountOut = valueobject.UnwrapNativeAmount(p.chainID, amountOut)
	}

	res, err := p.swap(false, indexIn == 0, amountOut)
	if err != nil {
		return nil, err
	}

	amountIn := res.Amount.ToBig()
	if p.isNative[indexIn] {
		amountIn = valueobject.WrapNativeAmount(p.chainID, amountIn)
	}

	return &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{
			Token:  tokenIn,
			Amount: amountIn,
		},
		RemainingTokenAmountOut: &pool.TokenAmount{
			Token:  tokenOut.Token,
			Amount: bignumber.ZeroBI,
		},
		Fee: &pool.TokenAmount{
			Token:  tokenIn,
			Amount: res.Fee.ToBig(),
		},
		Gas: p.gas(),
		SwapInfo: SwapInfo{
			NewActiveID:        res.NewActiveID,
			BinsReserveChanges: res.BinsReserveChanges,
		},
	}, nil
}

func (p *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	swapInfo, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		logger.WithFields(logger.Fields{
			"address": p.Info.Address,
		}).Warn("invalid swap info")
		return
	}

	// active bin ID
	p.activeId = swapInfo.NewActiveID

	// update reserves of bins
	totalBinReserveChanges := make(map[uint32][2]*uint256.Int)
	for _, b := range swapInfo.BinsReserveChanges {
		changes, ok := totalBinReserveChanges[b.BinID]
		if !ok {
			totalBinReserveChanges[b.BinID] = [2]*uint256.Int{
				new(uint256.Int).Sub(b.AmountXIn, b.AmountXOut),
				new(uint256.Int).Sub(b.AmountYIn, b.AmountYOut),
			}
			continue
		}

		changes[0].Add(changes[0], b.AmountXIn).Sub(changes[0], b.AmountXOut)
		changes[1].Add(changes[1], b.AmountYIn).Sub(changes[1], b.AmountYOut)
	}
	newBins := p.bins[:0]
	for _, b := range p.bins {
		if changes, ok := totalBinReserveChanges[b.ID]; ok {
			b.ReserveX = changes[0].Add(b.ReserveX, changes[0])
			b.ReserveY = changes[1].Add(b.ReserveY, changes[1])
		}

		newBins = append(newBins, b)
	}
	p.bins = newBins
}

func (p *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *p
	cloned.bins = slices.Clone(p.bins)
	return &cloned
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	tokenInAddress, tokenOutAddress := valueobject.AddrZero, valueobject.AddrZero
	if !p.isNative[p.GetTokenIndex(tokenIn)] {
		tokenInAddress = common.HexToAddress(tokenIn)
	}
	if !p.isNative[p.GetTokenIndex(tokenOut)] {
		tokenOutAddress = common.HexToAddress(tokenOut)
	}

	return PoolMetaInfo{
		Vault:       p.vault,
		PoolManager: p.binPoolManager,
		Permit2Addr: p.permit2,
		TokenIn:     tokenInAddress,
		TokenOut:    tokenOutAddress,
		Fee:         p.fee,
		SwapFee:     p.swapFee.Uint64(),
		Parameters:  p.parameters,
		HookAddress: p.hookAddress,
		HookData:    []byte{},
		BlockNumber: p.Info.BlockNumber,
	}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(PoolMetaInfo)
	return meta.TokenIn == valueobject.AddrZero
}

func (s *PoolSimulator) SwapReturnNativeOut(tokenIn, tokenOut string, _ valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(PoolMetaInfo)
	return meta.TokenOut == valueobject.AddrZero
}
