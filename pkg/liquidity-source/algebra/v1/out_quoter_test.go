package algebrav1

import (
	"fmt"
	"math/big"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"

	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// randomOutQuoterPool is an algebra-v1 pool with positions drawn from rng, some of them thin, sparse
// or away from the price.
func randomOutQuoterPool(t *testing.T, rng *rand.Rand) *PoolSimulator {
	t.Helper()
	spacing := []int{1, 10, 60, 200}[rng.Intn(4)]
	tick := rng.Intn(400_000) - 200_000
	net := map[int]*big.Int{}
	active := new(big.Int)
	for i, n := 0, 1+rng.Intn(30); i < n; i++ {
		lo := (tick/spacing - 1 - rng.Intn(1+rng.Intn(5000))) * spacing
		hi := (tick/spacing + 1 + rng.Intn(1+rng.Intn(5000))) * spacing
		if rng.Intn(4) == 0 {
			lo, hi = hi, hi+spacing*(1+rng.Intn(300))
		}
		liq := new(big.Int).Lsh(big.NewInt(1+rng.Int63n(1<<30)), uint(rng.Intn(70)))
		for _, e := range []struct {
			at   int
			sign int64
		}{{lo, 1}, {hi, -1}} {
			if net[e.at] == nil {
				net[e.at] = new(big.Int)
			}
			net[e.at].Add(net[e.at], new(big.Int).Mul(liq, big.NewInt(e.sign)))
		}
		if lo <= tick && tick < hi {
			active.Add(active, liq)
		}
	}
	var at []int
	for i, n := range net {
		if n.Sign() != 0 {
			at = append(at, i)
		}
	}
	sort.Ints(at)
	var ticks []string
	for _, i := range at {
		ticks = append(ticks, fmt.Sprintf(`{"Index":%d,"LiquidityGross":%s,"LiquidityNet":%s}`, i,
			new(big.Int).Abs(net[i]), net[i]))
	}
	var lo, hi v3Utils.Uint160
	_ = v3Utils.GetSqrtRatioAtTickV2(tick, &lo)
	_ = v3Utils.GetSqrtRatioAtTickV2(tick+1, &hi)
	price := new(big.Int).Add(lo.ToBig(), new(big.Int).Rand(rng, new(big.Int).Sub(hi.ToBig(), lo.ToBig())))
	extra := fmt.Sprintf(`{"liquidity":%s,"globalState":{"price":%s,"tick":%d,"feeZto":%d,"feeOtz":%d,`+
		`"community_fee_token0":%d,"community_fee_token1":%d,"unlocked":true},"ticks":[%s],"tickSpacing":%d}`,
		active, price, tick, rng.Intn(15000), rng.Intn(15000), rng.Intn(250), rng.Intn(250),
		strings.Join(ticks, ","), spacing)
	p, err := NewPoolSimulator(entity.Pool{Reserves: entity.PoolReserves{"1", "1"},
		Tokens: []*entity.PoolToken{{Address: "a"}, {Address: "b"}}, Extra: extra})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestOutQuoterMatchesCalcAmountOut quotes random pools both ways through an out-quoter and through
// CalcAmountOut, at amounts on a wide grid, at random and around every step edge of the quoter's
// walk, in a shuffled order, and needs equal results and errors.
func TestOutQuoterMatchesCalcAmountOut(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	quotes, edges := 0, 0
	for i := 0; i < 1500; i++ {
		p := randomOutQuoterPool(t, rng)
		for _, in := range []string{"a", "b"} {
			out := map[string]string{"a": "b", "b": "a"}[in]
			q := pool.NewOutQuoter(p, in, out)
			if q == nil {
				t.Fatal("no out-quoter")
			}
			var amounts []*big.Int
			for x := 1.0; x < 1e60; x *= 1.4 {
				a, _ := big.NewFloat(x).Int(nil)
				amounts = append(amounts, a)
			}
			for j := 0; j < 50; j++ {
				amounts = append(amounts, new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(rng.Intn(200)))))
			}
			rng.Shuffle(len(amounts), func(a, b int) { amounts[a], amounts[b] = amounts[b], amounts[a] })
			check := func(a *big.Int) {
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
			for _, a := range amounts {
				check(a)
			}
			// Around every mark the quoter's walk made, now that the amounts above walked it.
			for _, l := range q.(*OutQuoter).ladder {
				if l == nil {
					continue
				}
				for _, m := range l.marks {
					for d := int64(-2); d <= 2; d++ {
						if a := new(big.Int).Add(m.used.ToBig(), big.NewInt(d)); a.Sign() >= 0 {
							check(a)
							edges++
						}
					}
				}
			}
		}
	}
	t.Logf("%d quotes equal, %d around step edges", quotes, edges)
}
