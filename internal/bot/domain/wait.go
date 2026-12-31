package domain

import "time"

// waitCap is how many times wait_days a container's updates may be held in a
// row before ddum asks anyway. Without it, an image released more often than
// wait_days would never be offered.
const waitCap = 3

// Wait is where an update stands against wait_days.
type Wait struct {
	// TooNew: the version is younger than wait_days, so the policy engine
	// leaves it alone. A user may approve it anyway.
	TooNew bool
	// Waiting: it isn't announced yet either. False with TooNew set when newer
	// versions kept restarting the wait and ddum asks instead.
	Waiting bool
	Until   time.Time // when Waiting ends, if no newer version comes out
}

// UpdateWait applies wait_days to an update found at detected, in a run of
// held updates that began at since (zero: with this one).
func UpdateWait(days int, detected, since, now time.Time) Wait {
	if days <= 0 {
		return Wait{}
	}
	wait := time.Duration(days) * 24 * time.Hour
	w := Wait{Until: detected.Add(wait)}
	if !now.Before(w.Until) {
		return w
	}
	w.TooNew = true
	if !since.IsZero() {
		if limit := since.Add(waitCap * wait); limit.Before(w.Until) {
			w.Until = limit
		}
	}
	w.Waiting = now.Before(w.Until)
	return w
}
