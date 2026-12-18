package limitorder

import (
	"fmt"
	"math/big"
	"math/rand"
	"reflect"
	"testing"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
)

func randLOAmount(rng *rand.Rand, maxExp int) *big.Int {
	e := big.NewInt(int64(1 + rng.Intn(maxExp)))
	return new(big.Int).Rand(rng, new(big.Int).Exp(big.NewInt(10), e, nil))
}

// randomLOPool is a pool of tokens a and b whose orders vary in size, fill, fee, maker and allowed
// sender, with the limits a quote may come with.
func randomLOPool(rng *rand.Rand, id int) (*PoolSimulator, []pool.SwapLimit) {
	makers := []string{"m0", "m1", "m2", "m3", "m4"}[:1+rng.Intn(5)]
	senders := []string{"", "0x00000000000000000000000000000000000000a1", "0x00000000000000000000000000000000000000a2"}
	p := &PoolSimulator{
		Pool:          pool.Pool{Info: pool.PoolInfo{Address: fmt.Sprint("lo", id), Tokens: []string{"a", "b"}}},
		ordersMapping: map[int64]*order{},
	}
	scale := 1 + rng.Intn(24)
	nextID := int64(1)
	for side := range 2 {
		n := rng.Intn(40)
		if rng.Intn(10) == 0 {
			n = 200 + rng.Intn(400)
		}
		makerAsset, takerAsset := "b", "a" // Buy: a in, b out
		if side == 1 {
			makerAsset, takerAsset = "a", "b"
		}
		for range n {
			o := &order{
				ID:           nextID,
				OrderHash:    fmt.Sprint("h", nextID),
				Maker:        makers[rng.Intn(len(makers))],
				MakerAsset:   makerAsset,
				TakerAsset:   takerAsset,
				MakingAmount: randLOAmount(rng, scale),
				TakingAmount: randLOAmount(rng, scale),
			}
			nextID++
			if o.TakingAmount.Sign() == 0 && rng.Intn(2) == 0 {
				o.TakingAmount.SetInt64(1)
			}
			switch rng.Intn(4) {
			case 0:
				o.FilledMakingAmount = new(big.Int)
			case 1:
				o.FilledMakingAmount = new(big.Int).Rand(rng, new(big.Int).Add(o.MakingAmount, big.NewInt(1)))
			case 2:
				o.FilledMakingAmount = new(big.Int).Add(o.MakingAmount, big.NewInt(int64(rng.Intn(3))))
			default:
				o.FilledMakingAmount = new(big.Int)
				o.AvailableMakingAmount = new(big.Int).Rand(rng, new(big.Int).Add(o.MakingAmount, big.NewInt(1)))
			}
			o.FilledTakingAmount = new(big.Int)
			if rng.Intn(2) == 0 {
				o.MakerTokenFeePercent = uint32(rng.Intn(1001))
				o.IsTakerAssetFee = rng.Intn(2) == 0
			}
			if rng.Intn(3) == 0 {
				o.FeeConfig = big.NewInt(rng.Int63())
			}
			if rng.Intn(6) == 0 {
				o.AllowedSenders = senders[1+rng.Intn(2)]
			}
			p.ordersMapping[o.ID] = o
			if side == 0 {
				p.buyOrderIDs = append(p.buyOrderIDs, o.ID)
			} else {
				p.sellOrderIDs = append(p.sellOrderIDs, o.ID)
			}
		}
	}

	balances := func() map[string]*big.Int {
		m := map[string]*big.Int{}
		for _, mk := range makers {
			for _, asset := range []string{"a", "b"} {
				if rng.Intn(6) == 0 {
					continue // no balance
				}
				m[NewMakerAndAsset(mk, asset)] = randLOAmount(rng, scale+1)
			}
		}
		return m
	}
	inv := swaplimit.NewInventory("lo", balances())
	limits := []pool.SwapLimit{nil, inv, swaplimit.NewInventory("lo", balances()),
		swaplimit.NewInventoryWithAllowedSenders("lo", balances(), senders[1+rng.Intn(2)]),
		inv.Clone()}
	return p, limits
}

func TestOutQuoterMatchesCalcAmountOut(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	var amounts []*big.Int
	for x := 1.0; x < 1e30; x *= 1.3 {
		v, _ := new(big.Float).SetFloat64(x).Int(nil)
		amounts = append(amounts, v)
	}
	quotes := 0
	for id := range 400 {
		p, limits := randomLOPool(rng, id)
		for _, dir := range [][2]string{{"a", "b"}, {"b", "a"}} {
			q := pool.NewOutQuoter(p, dir[0], dir[1])
			if q == nil {
				t.Fatal("no out-quoter")
			}
			amts := append([]*big.Int{nil, new(big.Int), big.NewInt(-1)}, amounts...)
			for range 60 {
				amts = append(amts, randLOAmount(rng, 30))
			}
			rng.Shuffle(len(amts), func(i, j int) { amts[i], amts[j] = amts[j], amts[i] })
			// one limit for most of the curve, as a curve is built; now and then another
			limit := limits[rng.Intn(len(limits))]
			for _, a := range amts {
				l := limit
				if rng.Intn(8) == 0 {
					l = limits[rng.Intn(len(limits))]
				}
				out := dir[1]
				if rng.Intn(50) == 0 {
					out = "c"
				}
				param := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: dir[0], Amount: a},
					TokenOut: out, Limit: l}
				want, wantErr := p.CalcAmountOut(param)
				got, gotErr := q.CalcAmountOut(param)
				quotes++
				if (wantErr == nil) != (gotErr == nil) || wantErr != nil && wantErr.Error() != gotErr.Error() {
					t.Fatalf("pool %d %v amount %v: error %v, want %v", id, dir, a, gotErr, wantErr)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("pool %d %v amount %v limit %T:\n got %+v %+v\nwant %+v %+v", id, dir, a, l, got,
						got.SwapInfo, want, want.SwapInfo)
				}
			}
		}
	}
	t.Logf("%d quotes", quotes)
}
