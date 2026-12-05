package app

import "time"

const requestMinuteCount = 60

type RequestBucket struct {
	Minute  time.Time `json:"minute"`
	Success uint64    `json:"success"`
	Failed  uint64    `json:"failed"`
}

type requestMinute struct {
	minute          int64
	success, failed uint64
}

// 60 × 24 bytes = 1,440 bytes per line or service. UTC minutes identify slots,
// so idle periods need no timer or sweep.
type requestMinuteRing [requestMinuteCount]requestMinute

func minuteKey(at time.Time) int64 { return at.Truncate(time.Minute).Unix() / 60 }

func (r *requestMinuteRing) slot(minute int64) *requestMinute {
	return &r[(minute%requestMinuteCount+requestMinuteCount)%requestMinuteCount]
}

func (r *requestMinuteRing) record(at time.Time, success bool) {
	minute := minuteKey(at)
	b := r.slot(minute)
	if b.minute != minute {
		*b = requestMinute{minute: minute}
	}
	if success {
		b.success++
	} else {
		b.failed++
	}
}

func (r *requestMinuteRing) snapshot(now time.Time) []RequestBucket {
	out := make([]RequestBucket, 0)
	latest := minuteKey(now)
	for minute := latest - requestMinuteCount + 1; minute <= latest; minute++ {
		b := r.slot(minute)
		if b.minute != minute || (b.success == 0 && b.failed == 0) {
			continue
		}
		out = append(out, RequestBucket{Minute: time.Unix(minute*60, 0).UTC(), Success: b.success, Failed: b.failed})
	}
	return out
}
