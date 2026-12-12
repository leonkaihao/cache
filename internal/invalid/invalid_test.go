package invalid

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/leonkaihao/cache/v3/pkg/model"
	"github.com/stretchr/testify/assert"
)

var errBad = errors.New("bad name")

func TestCollection(t *testing.T) {
	ctx := context.Background()
	c := NewCollection("a/b", errBad)
	assert.Equal(t, "a/b", c.Name())

	keys, err := c.Keys(ctx)
	assert.Nil(t, keys)
	assert.ErrorIs(t, err, errBad)
	mm, err := c.MembersMap(ctx, "k")
	assert.Nil(t, mm)
	assert.ErrorIs(t, err, errBad)
	mms, err := c.MembersMaps(ctx, []string{"k"})
	assert.Nil(t, mms)
	assert.ErrorIs(t, err, errBad)
	assert.ErrorIs(t, c.Add(ctx, "k", []string{"m"}), errBad)
	assert.ErrorIs(t, c.Remove(ctx, "k", []string{"m"}), errBad)
	assert.ErrorIs(t, c.Clear(ctx, "k"), errBad)
	assert.ErrorIs(t, c.ClearAll(ctx), errBad)
	assert.ErrorIs(t, c.Delete(ctx), errBad)
}

func TestTimeline(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	q := model.QueryOptions{}
	tl := NewTimeline("a/b", errBad)
	assert.Equal(t, "a/b", tl.Name())

	assert.ErrorIs(t, tl.Append(ctx, "k", now, map[string]string{"f": "v"}, false), errBad)
	assert.ErrorIs(t, tl.Insert(ctx, "k", now, map[string]string{"f": "v"}, true), errBad)
	keys, err := tl.Keys(ctx, model.FilterOptions{})
	assert.Nil(t, keys)
	assert.ErrorIs(t, err, errBad)
	at, err := tl.GetAt(ctx, []string{"k"}, now, q)
	assert.Nil(t, at)
	assert.ErrorIs(t, err, errBad)
	rng, err := tl.GetRange(ctx, []string{"k"}, now, now, q)
	assert.Nil(t, rng)
	assert.ErrorIs(t, err, errBad)
	latest, err := tl.GetLatest(ctx, []string{"k"}, q)
	assert.Nil(t, latest)
	assert.ErrorIs(t, err, errBad)
	series, err := tl.Timeline(ctx, "k", q)
	assert.Nil(t, series)
	assert.ErrorIs(t, err, errBad)
	affected, err := tl.GetAffectedRange(ctx, "k", now, q)
	assert.Nil(t, affected)
	assert.ErrorIs(t, err, errBad)
	assert.ErrorIs(t, tl.Remove(ctx, []string{"k"}), errBad)
	assert.ErrorIs(t, tl.Clear(ctx), errBad)
	assert.ErrorIs(t, tl.Delete(ctx), errBad)
	assert.ErrorIs(t, tl.AddKeyLabels(ctx, "k", []string{"l"}), errBad)
	assert.ErrorIs(t, tl.RemoveKeyLabels(ctx, "k", []string{"l"}), errBad)
	labels, err := tl.KeyLabels(ctx, "k")
	assert.Nil(t, labels)
	assert.ErrorIs(t, err, errBad)

	opts := model.TimelineOptions{Retention: model.RetentionPolicy{MaxCount: 3}}
	assert.Same(t, tl, tl.WithOptions(opts))
	assert.Equal(t, model.TimelineOptions{}, tl.GetOptions())
}
