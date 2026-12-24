package pool

import (
	"context"
	"math/big"
	"strings"
	"time"

	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

var (
	errLogSampler = &zerolog.BurstSampler{Burst: 2, Period: 15 * time.Second}
)

type Pool struct {
	Info PoolInfo
}

func (p *Pool) CloneState() IPoolSimulator {
	return nil
}

func (p *Pool) GetInfo() PoolInfo {
	return p.Info
}

func (p *Pool) GetTokens() []string {
	return p.Info.Tokens
}

func (p *Pool) GetReserves() []*big.Int {
	return p.Info.Reserves
}

func (p *Pool) CalculateLimit() map[string]*big.Int {
	return nil
}

func (p *Pool) GetApprovalAddress(tokenIn, tokenOut string) string {
	return ""
}

// CanSwapTo is the base method to get all swappable tokens from a pool by a given token address
// Pools with custom logic should override this method
func (p *Pool) CanSwapTo(address string) []string {
	if p.GetTokenIndex(address) == -1 {
		return nil
	}
	result := make([]string, len(p.Info.Tokens)-1)
	i := 0
	for _, token := range p.Info.Tokens {
		if token != address {
			result[i] = token
			i++
		}
	}

	return result
}

// CanSwapFrom by default just call CanSwapTo assuming the pool is bidirectional.
// Pools with custom logic should override this method
func (p *Pool) CanSwapFrom(address string) []string {
	return p.CanSwapTo(address)
}

func (p *Pool) GetAddress() string {
	return p.Info.Address
}

func (p *Pool) GetExchange() string {
	return p.Info.Exchange
}

func (p *Pool) Equals(other IPoolSimulator) bool {
	return p.GetAddress() == other.GetAddress()
}

func (p *Pool) GetTokenIndex(address string) int {
	return p.Info.GetTokenIndex(address)
}

func (p *Pool) GetType() string {
	return p.Info.Type
}

type CalcAmountOutResult struct {
	TokenAmountOut         *TokenAmount
	Fee                    *TokenAmount
	RemainingTokenAmountIn *TokenAmount
	Gas                    int64
	SwapInfo               any
}

func (r *CalcAmountOutResult) IsValid() bool {
	isRemainingValid := r.RemainingTokenAmountIn == nil || (r.RemainingTokenAmountIn != nil && r.RemainingTokenAmountIn.Amount.Sign() >= 0)
	return r.TokenAmountOut != nil && r.TokenAmountOut.Amount != nil && r.TokenAmountOut.Amount.Sign() > 0 && isRemainingValid
}

type UpdateBalanceParams struct {
	TokenAmountIn  TokenAmount
	TokenAmountOut TokenAmount
	Fee            TokenAmount
	SwapInfo       any

	// Inventory is a reference to a per-request inventory balances.
	// key is tokenAddress, balance is big.Float
	// Must use reference (not copy)
	SwapLimitBig SwapLimitBig
}

type PoolInfo struct {
	Address     string
	Exchange    string
	Type        string
	Tokens      []string
	Reserves    []*big.Int
	SwapFee     *big.Int
	BlockNumber uint64
}

func (t *PoolInfo) GetTokenIndex(address string) int {
	for i, poolToken := range t.Tokens {
		if poolToken == address {
			return i
		}
	}
	return -1
}

type CalcAmountOutParams struct {
	TokenAmountIn TokenAmount
	TokenOut      string
	Limit         SwapLimitBig
}

type CalcAmountInParams struct {
	TokenAmountOut TokenAmount
	TokenIn        string
	Limit          SwapLimitBig
}

type CalcAmountInResult struct {
	TokenAmountIn           *TokenAmount
	RemainingTokenAmountOut *TokenAmount
	Fee                     *TokenAmount
	Gas                     int64
	SwapInfo                any
}

// CalcAmountOut wraps pool.CalcAmountOut and catch panic
func CalcAmountOut(ctx context.Context, pool IPoolSimulator, tokenAmountIn TokenAmount, tokenOut string,
	limit SwapLimit) (res *CalcAmountOutResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.Errorf("calcAmountOut panicked: %v", r)
			lg := log.Ctx(ctx).Sample(errLogSampler)
			lg.Warn().Stack().Err(err).Str("pool", pool.GetAddress()).Send()
		}
	}()

	return DefaultCalcAmtOut(ctx, pool, tokenAmountIn, tokenOut, limit)
}

// DefaultCalcAmtOut quotes with the native uint256 CalcAmtOut when the pool has one, and returns its error as is.
// Otherwise it uses the legacy big.Int CalcAmountOut.
func DefaultCalcAmtOut(ctx context.Context, pool IPoolSimulator, tokenAmountIn TokenAmount, tokenOut string,
	limit SwapLimit) (*CalcAmountOutResult, error) {
	if native, ok := pool.(ICalcAmtOut); ok {
		amtIn, err := tokenAmtFromBig(&tokenAmountIn)
		if err != nil {
			return nil, errors.Wrap(err, "token amount in")
		}
		res, err := native.CalcAmtOut(CalcAmtOutParams{
			TokenAmountIn: amtIn,
			TokenOut:      tokenOut,
			Limit:         limit,
		})
		if err != nil || res == nil {
			return nil, err
		}
		return calcAmountOutResultFromAmt(res), nil
	}
	legacy, ok := pool.(ILegacyCalcAmountOut)
	if !ok {
		return nil, errors.Errorf("pool %s has no CalcAmountOut or CalcAmtOut", pool.GetAddress())
	}
	return legacy.CalcAmountOut(CalcAmountOutParams{
		TokenAmountIn: tokenAmountIn,
		TokenOut:      tokenOut,
		Limit:         AsSwapLimitBig(limit),
	})
}

// InfoFromEntity returns the PoolInfo fields that every pool takes from its entity as they are.
// SwapFee is not set, because its unit differs between dexes. A reserve that is not a number becomes nil.
func InfoFromEntity(e *entity.Pool) PoolInfo {
	tokens := make([]string, len(e.Tokens))
	for i, token := range e.Tokens {
		tokens[i] = token.Address
	}
	values := make([]big.Int, len(e.Reserves))
	reserves := make([]*big.Int, len(e.Reserves))
	for i, reserve := range e.Reserves {
		if _, ok := values[i].SetString(reserve, 0); ok {
			reserves[i] = &values[i]
		}
	}
	return PoolInfo{
		Address:     e.Address,
		Exchange:    e.Exchange,
		Type:        e.Type,
		Tokens:      tokens,
		Reserves:    reserves,
		BlockNumber: e.BlockNumber,
	}
}

// FromEntity returns a Pool with InfoFromEntity's fields, lower-case tokens and the entity's SwapFee as an integer.
func FromEntity(e entity.Pool) Pool {
	info := InfoFromEntity(&e)
	for i, token := range info.Tokens {
		info.Tokens[i] = strings.ToLower(token)
	}
	info.SwapFee = big.NewInt(int64(e.SwapFee))
	return Pool{Info: info}
}
