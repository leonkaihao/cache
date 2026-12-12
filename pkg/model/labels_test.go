package model

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLabelSet(t *testing.T) {
	ls := LabelSet{}.From([]string{"a", "", "b"})
	assert.ElementsMatch(t, []string{"a", "b"}, ls.List())

	assert.True(t, ls.CheckAnd([]string{"a", "b"}))
	assert.False(t, ls.CheckAnd([]string{"a", "c"}))
	assert.True(t, ls.CheckAnd(nil))
	assert.True(t, ls.CheckOr([]string{"c", "b"}))
	assert.False(t, ls.CheckOr([]string{"c"}))
	assert.False(t, ls.CheckOr(nil))

	parsed := LabelSet{}.FromStr("x,,y")
	assert.Equal(t, LabelSet{"x": true, "y": true}, parsed)
	assert.ElementsMatch(t, []string{"x", "y"}, strings.Split(parsed.Format(), ","))
	assert.Equal(t, "", LabelSet{}.Format())

	cp := ls.Copy()
	cp["c"] = true
	assert.False(t, ls["c"], "Copy must not alias")
	assert.Equal(t, 2, len(ls))
}

func TestMembersMap(t *testing.T) {
	mm := MembersMap{"a": {}, "b": {}}
	assert.ElementsMatch(t, []string{"a", "b"}, mm.List())
	assert.True(t, mm.Exists("a"))
	assert.False(t, mm.Exists("c"))
	assert.Empty(t, MembersMap{}.List())
}

func TestValidateTimelineKey(t *testing.T) {
	assert.NoError(t, ValidateTimelineKey("device:1"))
	for _, key := range []string{"", "a/b", "/"} {
		err := ValidateTimelineKey(key)
		assert.True(t, errors.Is(err, ErrInvalidKey), "key %q: %v", key, err)
	}
}
