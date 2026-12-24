package pool

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

func TestInfoFromEntity(t *testing.T) {
	t.Parallel()

	uint256Max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	ep := entity.Pool{
		Address:     "0xAbC",
		Exchange:    "some-exchange",
		Type:        "some-type",
		SwapFee:     500,
		BlockNumber: 42,
		Tokens:      []*entity.PoolToken{{Address: "0xAa"}, {Address: "0xbb"}, {Address: "0xcc"}},
		Reserves:    entity.PoolReserves{"0", uint256Max.String(), "123"},
	}

	info := InfoFromEntity(&ep)

	assert.Equal(t, PoolInfo{
		Address:     "0xAbC", // the case is kept as is
		Exchange:    "some-exchange",
		Type:        "some-type",
		Tokens:      []string{"0xAa", "0xbb", "0xcc"},
		Reserves:    []*big.Int{new(big.Int), uint256Max, big.NewInt(123)},
		SwapFee:     nil, // its unit differs between dexes, so it is left to the caller
		BlockNumber: 42,
	}, info)

	// each reserve is its own number
	info.Reserves[0].SetInt64(7)
	assert.Equal(t, uint256Max, info.Reserves[1])
	assert.Equal(t, big.NewInt(123), info.Reserves[2])
	assert.Equal(t, entity.PoolReserves{"0", uint256Max.String(), "123"}, ep.Reserves)
}

func TestInfoFromEntity_Edges(t *testing.T) {
	t.Parallel()

	empty := InfoFromEntity(&entity.Pool{})
	assert.NotNil(t, empty.Tokens)
	assert.Empty(t, empty.Tokens)
	assert.NotNil(t, empty.Reserves)
	assert.Empty(t, empty.Reserves)

	// curve-like pools have more reserves than tokens; an unreadable reserve is nil
	info := InfoFromEntity(&entity.Pool{
		Tokens:   []*entity.PoolToken{{Address: "0xaa"}},
		Reserves: entity.PoolReserves{"1", "", "abc", "0x10", "-5"},
	})
	assert.Equal(t, []string{"0xaa"}, info.Tokens)
	assert.Equal(t, []*big.Int{big.NewInt(1), nil, nil, big.NewInt(16), big.NewInt(-5)}, info.Reserves)
}

func TestFromEntity(t *testing.T) {
	t.Parallel()

	p := FromEntity(entity.Pool{
		Address:     "0xAbC",
		Exchange:    "some-exchange",
		Type:        "some-type",
		SwapFee:     500,
		BlockNumber: 42,
		Tokens:      []*entity.PoolToken{{Address: "0xAa"}, {Address: "0xbb"}},
		Reserves:    entity.PoolReserves{"1", "2"},
	})
	assert.Equal(t, PoolInfo{
		Address:     "0xAbC",
		Exchange:    "some-exchange",
		Type:        "some-type",
		Tokens:      []string{"0xaa", "0xbb"},
		Reserves:    []*big.Int{big.NewInt(1), big.NewInt(2)},
		SwapFee:     big.NewInt(500),
		BlockNumber: 42,
	}, p.Info)
}
