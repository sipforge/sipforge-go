package invite

import (
	"time"

	"github.com/sipforge/sipforge-go"
)

// SetSessionTimerClockForTest installs a clock before using the service.
func SetSessionTimerClockForTest(service *Service, now func() time.Time, after func(*sipforge.Dialog, time.Duration, func()) (func(), error)) {
	service.timerNow = now
	service.timerAfter = after
}
