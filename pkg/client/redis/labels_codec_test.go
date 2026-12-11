package redis

import (
	"testing"

	"github.com/leonkaihao/cache/v3/pkg/model"
	"github.com/stretchr/testify/assert"
)

func TestLabelCodec(t *testing.T) {
	// Plain labels keep the pre-escaping format, so existing data reads back unchanged.
	plain := model.LabelSet{"a": true}
	assert.Equal(t, plain.Format(), encodeLabels(plain))
	assert.Equal(t, model.LabelSet{"a": true, "b": true}, decodeLabels("a,b"))
	assert.Equal(t, model.LabelSet{}, decodeLabels(""))

	for _, l := range []string{"a,b", "50%", "%2C", "%25", "%252C", ",", "%", ",,%%"} {
		got := decodeLabels(encodeLabels(model.LabelSet{l: true, "x": true}))
		assert.Equal(t, model.LabelSet{l: true, "x": true}, got, "label %q", l)
	}
}
