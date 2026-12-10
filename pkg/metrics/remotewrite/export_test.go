package remotewrite

import "time"

// SetBackoffForTest sets the time to wait before the first retry.
func SetBackoffForTest(c *Client, d time.Duration) {
	c.backoff = d
}
