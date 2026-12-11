package model

import (
	"errors"
	"fmt"
	"strings"
)

// ErrInvalidName is returned (wrapped) for a bucket, collection or timeline
// name that cannot be stored unambiguously. Test with errors.Is.
var ErrInvalidName = errors.New("invalid name")

// ValidateName reports whether name can be used as a bucket, collection or
// timeline name: it must not contain '/'. In the Redis storage layout '/'
// separates the name from what follows, so a name containing it could
// address, or delete, another object's data. Use ':' for hierarchical
// names, e.g. "device:west".
//
// NewBucket returns this error. CacheClient.Collection and
// CacheClient.Timeline cannot return an error, so for an invalid name they
// return an object, not registered with the client, whose methods all
// return it.
func ValidateName(name string) error {
	if strings.Contains(name, "/") {
		return fmt.Errorf("%w: %q must not contain '/'", ErrInvalidName, name)
	}
	return nil
}
