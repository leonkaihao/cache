//go:build integration

package redis

import "os"

// getRedisAddr returns the Redis address from the REDIS_ADDR environment
// variable, defaulting to localhost:6379. Every Redis test must connect
// through it so a run can be pointed at a disposable instance.
func getRedisAddr() string {
	if addr := os.Getenv("REDIS_ADDR"); addr != "" {
		return addr
	}
	return "localhost:6379"
}
