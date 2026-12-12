package coding

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type sample struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

func TestJsonCoderRoundTrip(t *testing.T) {
	cd := NewJsonCoder()
	s, err := cd.Encode(&sample{Name: "a", Count: 2})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"a","count":2}`, s)

	var out sample
	require.NoError(t, cd.Decode(s, &out))
	assert.Equal(t, sample{Name: "a", Count: 2}, out)
}

func TestJsonCoderErrors(t *testing.T) {
	cd := NewJsonCoder()
	s, err := cd.Encode(math.NaN())
	assert.Error(t, err, "NaN cannot be encoded as JSON")
	assert.Equal(t, "", s)

	var out sample
	assert.Error(t, cd.Decode("{not json", &out))
}

func TestJsonpbCoderRoundTrip(t *testing.T) {
	cd := NewJsonpbCoder()
	ts := timestamppb.New(time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC))
	s, err := cd.Encode(ts)
	require.NoError(t, err)
	assert.Equal(t, `"2024-01-02T03:04:05Z"`, s)

	out := &timestamppb.Timestamp{}
	require.NoError(t, cd.Decode(s, out))
	assert.True(t, ts.AsTime().Equal(out.AsTime()))
}

func TestJsonpbCoderErrors(t *testing.T) {
	cd := NewJsonpbCoder()
	_, err := cd.Encode(&sample{})
	assert.Error(t, err, "non-proto value")

	// Seconds beyond year 9999 cannot be marshalled.
	_, err = cd.Encode(&timestamppb.Timestamp{Seconds: math.MaxInt64})
	assert.Error(t, err)

	assert.Error(t, cd.Decode(`"x"`, &sample{}), "non-proto target")
	assert.Error(t, cd.Decode("not json", &timestamppb.Timestamp{}))
}
