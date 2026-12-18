package uniswapv3

import (
	"math/big"
	"math/rand"
	"sort"
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// randomLadderPool is a pool of a few positions at random ranges and sizes, some far apart and some
// thin, so swaps cross initialized ticks, empty words at zero and at nonzero liquidity, and the float
// walk over long runs of empty words.
func randomLadderPool(t *testing.T, rng *rand.Rand) *Pool {
	spacing := []int{1, 10, 50, 60, 100, 200}[rng.Intn(6)]
	fee := []FeeAmount{FeeLowest, FeeLow, FeeMedium, FeeHigh, 0, 50_000}[rng.Intn(6)]
	span := (MaxTick / spacing) - 1
	nets := map[int]*big.Int{}
	type position struct {
		lo, hi int
		l      *big.Int
	}
	var positions []position
	for range 1 + rng.Intn(6) {
		width := 1 + rng.Intn([]int{3, 300, 30_000, span}[rng.Intn(4)])
		lo := rng.Intn(2*span) - span
		hi := min(lo+width, span)
		if hi <= lo {
			continue
		}
		l := new(big.Int).Rand(rng, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(2+rng.Intn(24))), nil))
		l.Add(l, big.NewInt(1))
		positions = append(positions, position{lo * spacing, hi * spacing, l})
		for _, e := range []struct {
			tick int
			sign int64
		}{{lo * spacing, 1}, {hi * spacing, -1}} {
			if nets[e.tick] == nil {
				nets[e.tick] = new(big.Int)
			}
			nets[e.tick].Add(nets[e.tick], new(big.Int).Mul(l, big.NewInt(e.sign)))
		}
	}
	if len(positions) == 0 {
		return nil
	}
	var ticks []TickU256
	for idx, net := range nets {
		gross := new(big.Int).Abs(net) // enough to mark it initialized
		if gross.Sign() == 0 {
			gross.SetInt64(1)
		}
		ticks = append(ticks, TickU256{Index: idx, LiquidityGross: uint256.MustFromBig(gross),
			LiquidityNet: int256.MustFromBig(net)})
	}
	sort.Slice(ticks, func(i, j int) bool { return ticks[i].Index < ticks[j].Index })
	var cur int
	if rng.Intn(3) == 0 {
		cur = rng.Intn(2*MaxTick-2) - MaxTick + 1
	} else {
		p := positions[rng.Intn(len(positions))]
		cur = p.lo + rng.Intn(p.hi-p.lo)
	}
	liq := new(big.Int)
	for _, p := range positions {
		if p.lo <= cur && cur < p.hi {
			liq.Add(liq, p.l)
		}
	}
	var lo, hi uint256.Int
	require.NoError(t, GetSqrtRatioAtTick(cur, &lo))
	require.NoError(t, GetSqrtRatioAtTick(cur+1, &hi))
	var gap, off uint256.Int
	gap.Sub(&hi, &lo)
	if !gap.IsZero() {
		off.Mod(uint256.NewInt(rng.Uint64()), &gap)
	}
	lo.Add(&lo, &off)
	p, err := NewPool(fee, lo, *uint256.MustFromBig(liq), cur, ticks, spacing)
	require.NoError(t, err)
	return p
}

// A ladder's quote is Swap's, field for field, in any order of amounts, on random pools; and the
// float walk's marks were met.
func TestOutLadderMatchesSwap(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	var quotes, walkMarks int
	for range 3000 {
		p := randomLadderPool(t, rng)
		if p == nil {
			continue
		}
		for _, zeroForOne := range []bool{true, false} {
			var limit uint256.Int
			if rng.Intn(4) == 0 { // a limit past the price
				var target uint256.Int
				tick := p.TickCurrent + (rng.Intn(20_000)+1)*map[bool]int{true: -1, false: 1}[zeroForOne]
				if GetSqrtRatioAtTick(max(min(tick, MaxTick), MinTick), &target) == nil {
					limit = target
				}
			}
			l := p.NewOutLadder(zeroForOne, limit)
			var amounts []uint256.Int
			for x := 1.0; x < 1e40; x *= 1.3 {
				var a uint256.Int
				v, _ := new(big.Float).SetFloat64(x).Int(nil)
				a.SetFromBig(v)
				amounts = append(amounts, a)
			}
			for range 100 {
				var a uint256.Int
				a.SetFromBig(new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(1+rng.Intn(130)))))
				amounts = append(amounts, a)
			}
			rng.Shuffle(len(amounts), func(i, j int) { amounts[i], amounts[j] = amounts[j], amounts[i] })
			for _, a := range amounts {
				want, werr := p.Swap(zeroForOne, a, limit)
				got, gerr := l.Swap(a)
				require.Equal(t, werr, gerr, "amount %v", a.Dec())
				require.Equal(t, want, got, "amount %v", a.Dec())
				quotes++
			}
			// the edges of every mark: an input that ends at a mark, just before or after it, or at its safe bound
			var edges []uint256.Int
			for _, m := range l.marks {
				if !m.safeFrom.Eq(&m.cur.used) {
					walkMarks++
				}
				for _, base := range []uint256.Int{m.cur.used, m.safeFrom} {
					for _, d := range []int64{-2, -1, 0, 1, 2} {
						var a uint256.Int
						if d < 0 {
							if base.Lt(uint256.NewInt(uint64(-d))) {
								continue
							}
							a.SubUint64(&base, uint64(-d))
						} else {
							a.AddUint64(&base, uint64(d))
						}
						edges = append(edges, a)
					}
				}
			}
			fresh := p.NewOutLadder(zeroForOne, limit)
			for _, a := range edges {
				if a.BitLen() > 199 {
					continue
				}
				want, werr := p.Swap(zeroForOne, a, limit)
				for _, lad := range []*OutLadder{l, fresh} {
					got, gerr := lad.Swap(a)
					require.Equal(t, werr, gerr, "edge amount %v", a.Dec())
					require.Equal(t, want, got, "edge amount %v", a.Dec())
					quotes++
				}
			}
		}
	}
	t.Logf("%d quotes, %d float-walk marks", quotes, walkMarks)
	require.Positive(t, walkMarks)
}

// The out-quoter is registered for the uniswap-v3 simulator itself, not for a type that embeds it.
func TestOutQuoterIsRegisteredForTheV3SimulatorOnly(t *testing.T) {
	type wrapped struct{ *PoolSimulator }
	sim := &PoolSimulator{V3Pool: &Pool{}}
	sim.Info.Tokens = []string{"a", "b"}
	require.NotNil(t, pool.NewOutQuoter(sim, "a", "b"))
	require.Nil(t, pool.NewOutQuoter(sim, "a", "c"))
	require.Nil(t, pool.NewOutQuoter(wrapped{sim}, "a", "b"))
}
