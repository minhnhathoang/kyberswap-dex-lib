package uniswapv3

import (
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func TestGasOf(t *testing.T) {
	t.Parallel()

	g := Gas{BaseGas: 100_000, CrossInitTickGas: 30_000, CrossEmptyWordGas: 6_000}
	tests := []struct {
		name         string
		gas          Gas
		ticks, words int
		want         int64
	}{
		{"no crossing", g, 0, 0, 100_000},
		{"one tick", g, 1, 0, 130_000},
		{"one word", g, 0, 1, 106_000},
		{"ticks and words", g, 5, 7, 100_000 + 5*30_000 + 7*6_000},
		{"zero model", Gas{}, 9, 9, 0},
		{"no word price", Gas{BaseGas: 1, CrossInitTickGas: 2}, 3, 1_000, 7},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.gas.Of(tc.ticks, tc.words))
		})
	}
}

// TestCrossingGasByPoolType pins the gas of each Uniswap V3 pool type per initialized tick crossed and per
// tick-bitmap word walked, as measured on Base call traces, and checks that a quote's gas grows by exactly
// these amounts. Pool types without a measurement keep the old model, and an exchange override (aero-cl)
// still wins over its pool type.
func TestCrossingGasByPoolType(t *testing.T) {
	t.Parallel()

	oldGas := Gas{BaseGas: 109334, CrossInitTickGas: 21492, CrossEmptyWordGas: 2500}
	tests := []struct {
		dexType, exchange string
		want              Gas
	}{
		{DexTypeUniswapV3, valueobject.ExchangeUniSwapV3, Gas{BaseGas: 109334, CrossInitTickGas: 29500, CrossEmptyWordGas: 6100}},
		{DexTypeUniswapV3, "", Gas{BaseGas: 109334, CrossInitTickGas: 29500, CrossEmptyWordGas: 6100}},
		{DexTypePancakeV3, "pancake-v3", Gas{BaseGas: 109334, CrossInitTickGas: 31200, CrossEmptyWordGas: 7600}},
		{DexTypeSlipstream, "aerodrome-cl", Gas{BaseGas: 109334, CrossInitTickGas: 38200, CrossEmptyWordGas: 8900}},
		{DexTypeSolidlyV3, "solidly-v3", Gas{BaseGas: 109334, CrossInitTickGas: 21492, CrossEmptyWordGas: 7000}},
		{DexTypeRamsesV2, "ramses-v2", oldGas},
		{DexTypeNuriV2, "nuri-v2", oldGas},
		{"", valueobject.ExchangeUniSwapV3, oldGas},
		{DexTypeUniswapV3, valueobject.ExchangeAeroCL, Gas{BaseGas: 310000, CrossInitTickGas: 75000, CrossEmptyWordGas: 2500}},
		{DexTypeSlipstream, valueobject.ExchangeAeroCL, Gas{BaseGas: 310000, CrossInitTickGas: 75000, CrossEmptyWordGas: 2500}},
		// A fork's pool found since the merge is stamped uniswapv3: the model follows the type.
		{DexTypeUniswapV3, "aerodrome-cl", Gas{BaseGas: 109334, CrossInitTickGas: 29500, CrossEmptyWordGas: 6100}},
	}

	// token0 = UNI, token1 = WETH; from no initialized tick crossed to many, and words walked in the gaps.
	const token0, token1 = "0x1f9840a85d5af5bf1d1762f925bdaddc4201f984", "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2"
	swaps := []struct{ tokenIn, tokenOut, amountIn string }{
		{token1, token0, "100000000000000000"},
		{token0, token1, "10000000000000000000"},
		{token0, token1, "100000000000000000000000"},
		{token1, token0, "5000000000000000000000000000"},
		{token0, token1, "1000000000000000000000000000000000"},
	}

	for _, tc := range tests {
		t.Run(tc.dexType+"/"+tc.exchange, func(t *testing.T) {
			t.Parallel()

			var p entity.Pool
			require.NoError(t, json.Unmarshal([]byte(poolEncoded), &p))
			p.Type, p.Exchange = tc.dexType, tc.exchange
			sim, err := NewPoolSimulator(p, valueobject.ChainIDEthereum)
			require.NoError(t, err)
			require.Equal(t, tc.want, sim.Gas)

			var maxTicks, maxWords int
			for _, s := range swaps {
				// The product paths (CalcAmtOut, CalcAmtIn); the counters come from the swap walk, not from
				// the gas model under test.
				var in uint256.Int
				require.False(t, in.SetFromBig(bignumber.NewBig10(s.amountIn)))
				res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
					TokenAmountIn: pool.TokenAmt{Token: s.tokenIn, Amount: in},
					TokenOut:      s.tokenOut,
				})
				require.NoError(t, err)
				sr, err := sim.V3Pool.GetOutputAmountV2(s.tokenIn == token0, in, uint256.Int{})
				require.NoError(t, err)
				ticks, words := sr.CrossInitTickLoops, sr.CrossEmptyWordLoops
				assert.Equal(t, tc.want.BaseGas+tc.want.CrossInitTickGas*int64(ticks)+
					tc.want.CrossEmptyWordGas*int64(words), res.Gas, "exact in %s", s.amountIn)
				maxTicks, maxWords = max(maxTicks, ticks), max(maxWords, words)

				// Exact out of the same output prices its own walk the same way.
				out := res.TokenAmountOut.Amount
				resIn, err := sim.CalcAmtIn(pool.CalcAmtInParams{
					TokenAmountOut: pool.TokenAmt{Token: s.tokenOut, Amount: out},
					TokenIn:        s.tokenIn,
				})
				require.NoError(t, err)
				ir, _, err := sim.V3Pool.GetInputAmountExactInEnd(s.tokenIn == token0, out, uint256.Int{})
				require.NoError(t, err)
				assert.Equal(t, tc.want.BaseGas+tc.want.CrossInitTickGas*int64(ir.CrossInitTickLoops)+
					tc.want.CrossEmptyWordGas*int64(ir.CrossEmptyWordLoops), resIn.Gas, "exact out %s", s.amountIn)
				maxWords = max(maxWords, ir.CrossEmptyWordLoops)
			}
			require.GreaterOrEqual(t, maxTicks, 2, "some swap must cross several initialized ticks")
			require.GreaterOrEqual(t, maxWords, 1, "some swap must walk an empty word")
		})
	}
}
