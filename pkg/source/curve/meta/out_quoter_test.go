package meta

import (
	"fmt"
	"math/big"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/plain"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func randomReserve(rng *rand.Rand, dec int) *big.Int {
	r := new(big.Int).Mul(big.NewInt(1+rng.Int63n(1_000_000_000)), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(dec+rng.Intn(4))), nil))
	if rng.Intn(40) == 0 {
		r.SetInt64(int64(rng.Intn(3)))
	}
	return r
}

// randomA is A and the times of a ramp to it: one pool in five ramps, so that A changes with time.
func randomA(rng *rand.Rand) (initialA, futureA, initialATime, futureATime int64) {
	futureA = []int64{100, 5000, 20000, 500000}[rng.Intn(4)]
	initialA, initialATime = futureA, time.Now().Unix()-3600
	if rng.Intn(5) == 0 {
		initialA, futureATime = 1+rng.Int63n(2*futureA), time.Now().Unix()+3600
	}
	return
}

// randomOutQuoterPool is a meta pool of one coin and the LP token of a plain base pool of 2 to 4 coins,
// with balances, decimals, A and fees of both pools drawn from rng.
func randomOutQuoterPool(t *testing.T, rng *rand.Rand) *PoolSimulator {
	t.Helper()
	n := 2 + rng.Intn(3)
	var tokens []*entity.PoolToken
	var reserves, rates []string
	supply := new(big.Int)
	for i := range n {
		dec := []int{6, 8, 18}[rng.Intn(3)]
		tokens = append(tokens, &entity.PoolToken{Address: fmt.Sprintf("t%d", i), Decimals: uint8(dec), Swappable: true})
		r := randomReserve(rng, dec)
		reserves = append(reserves, r.String())
		supply.Add(supply, new(big.Int).Mul(r, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(18-dec)), nil)))
		rates = append(rates, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(36-dec)), nil).String())
	}
	if rng.Intn(20) == 0 {
		supply.SetInt64(0)
	}
	reserves = append(reserves, supply.String())
	a0, a1, t0, t1 := randomA(rng)
	basePool, err := plain.NewPoolSimulator(entity.Pool{
		Address: "base", Exchange: "curve-stable-plain", Type: "curve-stable-plain",
		Reserves: reserves, Tokens: tokens,
		Extra: fmt.Sprintf(`{"InitialA":"%d","FutureA":"%d","InitialATime":%d,"FutureATime":%d,"SwapFee":"%d","AdminFee":"5000000000","RateMultipliers":["%s"]}`,
			a0*100, a1*100, t0, t1, rng.Int63n(50_000_000), strings.Join(rates, `","`)),
		StaticExtra: `{"APrecision":"100","LpToken":"lpbase"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	dec := []int{6, 18}[rng.Intn(2)]
	a0, a1, t0, t1 = randomA(rng)
	p, err := NewPoolSimulator(entity.Pool{
		Address: "meta", Exchange: "curve-meta", Type: "curve-meta",
		Reserves: []string{randomReserve(rng, dec).String(), randomReserve(rng, 18).String(), "0"},
		Tokens:   []*entity.PoolToken{{Address: "m0", Decimals: uint8(dec)}, {Address: "lpbase", Decimals: 18}},
		Extra: fmt.Sprintf(`{"initialA":"%d","futureA":"%d","initialATime":%d,"futureATime":%d,"swapFee":"%d","adminFee":"5000000000"}`,
			a0*100, a1*100, t0, t1, rng.Int63n(50_000_000)),
		StaticExtra: fmt.Sprintf(`{"lpToken":"lpmeta","basePool":"base","rateMultiplier":"%s","aPrecision":"100","precisionMultipliers":["1","1"],"rates":["",""]}`,
			new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(36-dec)), nil)),
	}, map[string]pool.IPoolSimulator{"base": basePool})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func outQuoterAmounts(rng *rand.Rand) []*big.Int {
	var out []*big.Int
	for x := 1.0; x < 1e30; x *= 1.5 {
		v, _ := new(big.Float).SetFloat64(x).Int(nil)
		out = append(out, v)
	}
	for range 40 {
		out = append(out, new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(1+rng.Intn(100)))))
	}
	return out
}

func calcOutRecovered(q interface {
	CalcAmountOut(pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error)
}, p pool.CalcAmountOutParams) (r *pool.CalcAmountOutResult, err error) {
	defer func() {
		if x := recover(); x != nil {
			r, err = nil, fmt.Errorf("panic: %v", x)
		}
	}()
	return q.CalcAmountOut(p)
}

func showOut(r *pool.CalcAmountOutResult) string {
	if r == nil || r.TokenAmountOut == nil {
		return fmt.Sprintf("%+v", r)
	}
	return fmt.Sprintf("out=%v fee=%v gas=%d", r.TokenAmountOut, r.Fee, r.Gas)
}

// TestOutQuoterMatchesCalcAmountOut quotes random meta pools through the out-quoter and through
// CalcAmountOut, between every pair of the pool's and its base pool's coins: every result and error must
// be the same.
func TestOutQuoterMatchesCalcAmountOut(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(7))
	var quotes, failed int
	for range 150 {
		p := randomOutQuoterPool(t, rng)
		toks := append(p.GetTokens(), "unknown")
		for _, in := range toks {
			for _, out := range toks {
				q := pool.NewOutQuoter(p, in, out)
				if q == nil {
					t.Fatal("no out-quoter")
				}
				for _, amt := range outQuoterAmounts(rng) {
					param := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: in, Amount: amt}, TokenOut: out}
					// While A ramps it changes every second, so a quote is checked against CalcAmountOut's
					// results just before and after it, until both of those fall in the same second.
					var want, got *pool.CalcAmountOutResult
					var wantErr, gotErr error
					for {
						want, wantErr = calcOutRecovered(p, param)
						got, gotErr = calcOutRecovered(q, param)
						again, againErr := calcOutRecovered(p, param)
						if fmt.Sprint(wantErr) == fmt.Sprint(againErr) && reflect.DeepEqual(want, again) {
							break
						}
					}
					quotes++
					if wantErr != nil {
						failed++
					}
					if fmt.Sprint(wantErr) != fmt.Sprint(gotErr) || !reflect.DeepEqual(want, got) {
						t.Fatalf("%s->%s %v: CalcAmountOut %s, %v; out-quoter %s, %v", in, out, amt, showOut(want), wantErr, showOut(got), gotErr)
					}
				}
			}
		}
	}
	t.Logf("%d quotes, %d of them errors", quotes, failed)
}
