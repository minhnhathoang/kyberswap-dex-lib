package base

import (
	"fmt"
	"math/big"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// randomOutQuoterPool is a base pool of 2 to 4 coins with reserves, decimals, A and fee drawn from rng:
// some reserves empty or far apart, so that solving for D fails, and some pools with A ramping.
func randomOutQuoterPool(t *testing.T, rng *rand.Rand) *PoolSimulator {
	t.Helper()
	n := 2 + rng.Intn(3)
	var tokens []*entity.PoolToken
	var reserves []string
	var rates []string
	supply := new(big.Int)
	for i := range n {
		dec := []int{2, 6, 8, 18}[rng.Intn(4)]
		tokens = append(tokens, &entity.PoolToken{Address: fmt.Sprintf("t%d", i), Decimals: uint8(dec), Swappable: true})
		r := new(big.Int).Mul(big.NewInt(1+rng.Int63n(1_000_000_000)), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(dec+rng.Intn(4))), nil))
		if rng.Intn(40) == 0 {
			r.SetInt64(int64(rng.Intn(3)))
		}
		reserves = append(reserves, r.String())
		supply.Add(supply, r)
		rates = append(rates, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(36-dec)), nil).String())
	}
	reserves = append(reserves, supply.String())
	a := []int64{1, 50, 1000, 20000, 500000, 5000000}[rng.Intn(6)]
	initialA, futureATime := a, int64(0)
	if rng.Intn(5) == 0 {
		initialA = 1 + rng.Int63n(2*a)
		futureATime = time.Now().Unix() + 3600
	}
	var mults []string
	for _, tok := range tokens {
		mults = append(mults, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(18-tok.Decimals)), nil).String())
	}
	extra := fmt.Sprintf(`{"initialA":"%d","futureA":"%d","initialATime":%d,"futureATime":%d,"swapFee":"%d","adminFee":"5000000000"}`,
		initialA, a, time.Now().Unix()-3600, futureATime, rng.Int63n(50_000_000))
	p, err := NewPoolSimulator(entity.Pool{
		Address: "pool", Exchange: "curve-base", Type: "curve-base",
		Reserves: reserves, Tokens: tokens, Extra: extra,
		StaticExtra: fmt.Sprintf(`{"lpToken":"lp","aPrecision":"100","precisionMultipliers":["%s"],"rates":["%s"]}`,
			strings.Join(mults, `","`), strings.Join(rates, `","`)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func outQuoterAmounts(rng *rand.Rand) []*big.Int {
	var out []*big.Int
	for x := 1.0; x < 1e30; x *= 1.3 {
		v, _ := new(big.Float).SetFloat64(x).Int(nil)
		out = append(out, v)
	}
	for range 60 {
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

// TestOutQuoterMatchesCalcAmountOut quotes random pools through the out-quoter and through CalcAmountOut:
// every result and error must be the same.
func TestOutQuoterMatchesCalcAmountOut(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(7))
	var quotes, failed int
	for range 100 {
		p := randomOutQuoterPool(t, rng)
		toks := p.GetTokens()
		if rng.Intn(10) == 0 {
			toks = append(toks, "lp", "unknown")
		}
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

func showOut(r *pool.CalcAmountOutResult) string {
	if r == nil {
		return "<nil>"
	}
	return fmt.Sprintf("out=%v fee=%v", r.TokenAmountOut, r.Fee)
}
