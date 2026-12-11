// Package invalid provides the collection and timeline that
// CacheClient.Collection and CacheClient.Timeline return for an invalid
// name: every method returns the validation error, and nothing is stored.
package invalid

import (
	"context"
	"time"

	"github.com/leonkaihao/cache/v3/pkg/model"
)

// Collection is a model.CacheCollection whose methods all return Err.
type Collection struct {
	name string
	err  error
}

// NewCollection returns a collection named name whose methods return err.
func NewCollection(name string, err error) *Collection {
	return &Collection{name: name, err: err}
}

var _ model.CacheCollection = (*Collection)(nil)

func (c *Collection) Name() string                                   { return c.name }
func (c *Collection) Keys(context.Context) ([]string, error)         { return nil, c.err }
func (c *Collection) Add(context.Context, string, []string) error    { return c.err }
func (c *Collection) Remove(context.Context, string, []string) error { return c.err }
func (c *Collection) Clear(context.Context, string) error            { return c.err }
func (c *Collection) ClearAll(context.Context) error                 { return c.err }
func (c *Collection) Delete(context.Context) error                   { return c.err }
func (c *Collection) MembersMap(context.Context, string) (model.MembersMap, error) {
	return nil, c.err
}
func (c *Collection) MembersMaps(context.Context, []string) ([]model.MembersMap, error) {
	return nil, c.err
}

// Timeline is a model.CacheTimeline whose methods all return Err.
type Timeline struct {
	name string
	err  error
}

// NewTimeline returns a timeline named name whose methods return err.
func NewTimeline(name string, err error) *Timeline {
	return &Timeline{name: name, err: err}
}

var _ model.CacheTimeline = (*Timeline)(nil)

func (t *Timeline) Name() string { return t.name }
func (t *Timeline) Append(context.Context, string, time.Time, map[string]string, bool) error {
	return t.err
}
func (t *Timeline) Insert(context.Context, string, time.Time, map[string]string, bool) error {
	return t.err
}
func (t *Timeline) Keys(context.Context, model.FilterOptions) ([]string, error) { return nil, t.err }
func (t *Timeline) GetAt(context.Context, []string, time.Time, model.QueryOptions) ([]map[string]*model.FieldTimeValue, error) {
	return nil, t.err
}
func (t *Timeline) GetRange(context.Context, []string, time.Time, time.Time, model.QueryOptions) ([][]*model.TimeValue, error) {
	return nil, t.err
}
func (t *Timeline) GetLatest(context.Context, []string, model.QueryOptions) ([]map[string]*model.FieldTimeValue, error) {
	return nil, t.err
}
func (t *Timeline) Timeline(context.Context, string, model.QueryOptions) (map[string][]*model.FieldTimeValue, error) {
	return nil, t.err
}
func (t *Timeline) GetAffectedRange(context.Context, string, time.Time, model.QueryOptions) ([]*model.TimeValue, error) {
	return nil, t.err
}
func (t *Timeline) Remove(context.Context, []string) error                  { return t.err }
func (t *Timeline) Clear(context.Context) error                             { return t.err }
func (t *Timeline) Delete(context.Context) error                            { return t.err }
func (t *Timeline) AddKeyLabels(context.Context, string, []string) error    { return t.err }
func (t *Timeline) RemoveKeyLabels(context.Context, string, []string) error { return t.err }
func (t *Timeline) KeyLabels(context.Context, string) (model.LabelSet, error) {
	return nil, t.err
}
func (t *Timeline) WithOptions(model.TimelineOptions) model.CacheTimeline { return t }
func (t *Timeline) GetOptions() model.TimelineOptions                     { return model.TimelineOptions{} }
