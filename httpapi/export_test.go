package httpapi

import "time"

// SetHeartbeatInterval shortens the SSE heartbeat for tests and returns a restore func.
func SetHeartbeatInterval(d time.Duration) (restore func()) {
	saved := heartbeatInterval
	heartbeatInterval = d
	return func() { heartbeatInterval = saved }
}
