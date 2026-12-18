package liquiditybookv21

import (
	"math/big"
	"math/rand"
	"reflect"
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func randomOutQuoterPool(rng *rand.Rand) *PoolSimulator {
	active := uint32(1<<23) + uint32(rng.Intn(2000)) - 1000
	var bins []BinU256
	n := 1 + rng.Intn(120)
	id := active - uint32(rng.Intn(n))
	for i := 0; i < n; i++ {
		res := func(on bool) *uint256.Int {
			if !on || rng.Intn(8) == 0 {
				return new(uint256.Int)
			}
			return new(uint256.Int).Lsh(uint256.NewInt(1+uint64(rng.Int63n(1<<30))), uint(rng.Intn(70)))
		}
		bins = append(bins, BinU256{ID: id, ReserveX: res(id >= active), ReserveY: res(id <= active)})
		id += 1 + uint32(rng.Intn(3))
	}
	return &PoolSimulator{
		Pool:           pool.Pool{Info: pool.PoolInfo{Tokens: []string{"x", "y"}}},
		blockTimestamp: 1_000_000,
		staticFeeParams: staticFeeParams{BaseFactor: uint16(rng.Intn(20000)), FilterPeriod: 30, DecayPeriod: 600,
			ReductionFactor: 5000, VariableFeeControl: uint32(rng.Intn(2_000_000)),
			ProtocolShare: uint16(rng.Intn(2500)), MaxVolatilityAccumulator: uint32(rng.Intn(400_000))},
		variableFeeParams: variableFeeParams{VolatilityAccumulator: uint32(rng.Intn(200_000)),
			VolatilityReference: uint32(rng.Intn(100_000)), IdReference: active - 5 + uint32(rng.Intn(10)),
			TimeOfLastUpdate: 1_000_000 - uint64(rng.Intn(1200))},
		activeBinID: active,
		binStep:     []uint16{1, 5, 10, 25, 100}[rng.Intn(5)],
		bins:        bins,
	}
}

// TestOutQuoterMatchesCalcAmountOut quotes random pools on both sides through an out-quoter and
// through CalcAmountOut, at amounts on a wide grid, at random, and around every bin edge of the
// quoter's walk, in a shuffled order, and needs equal results and errors.
func TestOutQuoterMatchesCalcAmountOut(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	quotes, edges := 0, 0
	for i := 0; i < 1500; i++ {
		p := randomOutQuoterPool(rng)
		for _, in := range []string{"x", "y"} {
			out := map[string]string{"x": "y", "y": "x"}[in]
			q := pool.NewOutQuoter(p, in, out)
			if q == nil {
				t.Fatal("no out-quoter")
			}
			var amounts []*big.Int
			for x := 1.0; x < 1e45; x *= 1.4 {
				a, _ := big.NewFloat(x).Int(nil)
				amounts = append(amounts, a)
			}
			for j := 0; j < 50; j++ {
				amounts = append(amounts, new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(rng.Intn(150)))))
			}
			l := p.walkOut(in == "x")
			for _, m := range l.marks {
				for d := int64(-2); d <= 2; d++ {
					a := new(big.Int).Add(m.used.ToBig(), big.NewInt(d))
					if a.Sign() >= 0 {
						amounts = append(amounts, a)
						edges++
					}
				}
			}
			rng.Shuffle(len(amounts), func(a, b int) { amounts[a], amounts[b] = amounts[b], amounts[a] })
			for _, a := range amounts {
				param := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: in, Amount: a}, TokenOut: out}
				want, errWant := p.CalcAmountOut(param)
				got, errGot := q.CalcAmountOut(param)
				if !reflect.DeepEqual(errWant, errGot) {
					t.Fatalf("pool %d %s %s: errors %v, %v", i, in, a, errWant, errGot)
				}
				if !reflect.DeepEqual(want, got) {
					t.Fatalf("pool %d %s %s: results differ:\n%+v\n%+v", i, in, a, want, got)
				}
				quotes++
			}
		}
	}
	t.Logf("%d quotes equal, %d around bin edges", quotes, edges)
}
