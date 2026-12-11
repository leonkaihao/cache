package mem

import (
	"sync"

	"github.com/leonkaihao/cache/v3/internal/invalid"
	"github.com/leonkaihao/cache/v3/pkg/model"
)

type client struct {
	bkts        map[string]model.CacheBucket
	collections map[string]model.CacheCollection
	timelines   map[string]model.CacheTimeline
	mu          sync.Mutex // guards bkts, collections and timelines
}

func NewClient() model.CacheClient {
	Logger.Info("in-mem cache client started")
	return &client{
		bkts:        make(map[string]model.CacheBucket),
		collections: make(map[string]model.CacheCollection),
		timelines:   make(map[string]model.CacheTimeline),
	}
}

func (cli *client) WithBucket(bkt model.CacheBucket) model.CacheBucket {
	if bkt == nil {
		return nil
	}
	cli.mu.Lock()
	defer cli.mu.Unlock()

	cli.bkts[bkt.Name()] = bkt
	return bkt
}

func (cli *client) Bucket(name string) model.CacheBucket {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	return cli.bkts[name]
}

func (cli *client) Buckets() []model.CacheBucket {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	bkts := make([]model.CacheBucket, len(cli.bkts))
	var i int
	for _, bkt := range cli.bkts {
		bkts[i] = bkt
		i++
	}
	return bkts
}

func (cli *client) RemoveBucket(bktName string) {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	delete(cli.bkts, bktName)
}

// Collection returns the named collection, creating it on first use. For a
// name model.ValidateName rejects, it returns a collection whose methods all
// return that error.
func (cli *client) Collection(name string) model.CacheCollection {
	if err := model.ValidateName(name); err != nil {
		return invalid.NewCollection(name, err)
	}
	cli.mu.Lock()
	defer cli.mu.Unlock()

	clt, ok := cli.collections[name]
	if !ok {
		clt = newCacheCollection(cli, name)
		cli.collections[name] = clt
	}
	return clt

}

func (cli *client) Collections() []model.CacheCollection {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	result := []model.CacheCollection{}
	for _, clt := range cli.collections {
		result = append(result, clt)
	}
	return result
}

func (cli *client) RemoveCollection(name string) {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	delete(cli.collections, name)
}

// Timeline returns the named timeline, creating it on first use. For a name
// model.ValidateName rejects, it returns a timeline whose methods all return
// that error.
func (cli *client) Timeline(name string) model.CacheTimeline {
	if err := model.ValidateName(name); err != nil {
		return invalid.NewTimeline(name, err)
	}
	cli.mu.Lock()
	defer cli.mu.Unlock()

	tl, ok := cli.timelines[name]
	if !ok {
		tl = &memTimeline{
			name:       name,
			data:       make(map[string]*timelineData),
			retention:  model.RetentionPolicy{Strategy: model.RetentionMax},
			keyLabels:  make(map[string]map[string]bool),
			labelIndex: make(map[string]map[string]bool),
			globalTS:   make(map[string]int64),
			client:     cli,
		}
		cli.timelines[name] = tl
	}
	return tl
}

func (cli *client) Timelines() []model.CacheTimeline {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	result := make([]model.CacheTimeline, 0, len(cli.timelines))
	for _, tl := range cli.timelines {
		result = append(result, tl)
	}
	return result
}

func (cli *client) RemoveTimeline(name string) error {
	cli.mu.Lock()
	defer cli.mu.Unlock()

	delete(cli.timelines, name)
	return nil
}
