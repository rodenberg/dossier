package indexing

// A quick check runs on a timer as well: it compares the files on disk with
// the index by size and time, reads only new or changed ones and drops the
// rows of files that are gone. The watcher catches most changes; this catches
// those made while it could not see them.

import (
	"time"

	"dossier/src/shared/failures"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
)

const (
	intervalKey     = "index.intervalMinutes"
	defaultInterval = 15
	maximumInterval = 24 * 60
)

// SetDevice wires the preferences of this device.
//
//wails:ignore
func (service *Service) SetDevice(device *preferences.DeviceStore) {
	service.device = device
}

// Interval is the minutes between quick checks, 0 when they are off.
func (service *Service) Interval() (int, error) {
	current, err := service.holder.Current()
	if err != nil {
		return 0, err
	}
	return service.interval(current), nil
}

// SetInterval changes how often the quick check runs.
func (service *Service) SetInterval(minutes int) error {
	current, err := service.holder.Current()
	if err != nil {
		return err
	}
	if minutes < 0 || minutes > maximumInterval {
		return failures.New(failures.KindInvalidInput, "Choose from 0 (off) to 1440 minutes.")
	}
	if err := preferences.SetJSON(service.device.For(current.WorkspaceID), intervalKey, minutes); err != nil {
		return err
	}
	service.schedule(current)
	return nil
}

func (service *Service) interval(current *session.Session) int {
	minutes := defaultInterval
	if service.device != nil {
		preferences.JSON(service.device.For(current.WorkspaceID), intervalKey, &minutes)
	}
	return min(max(minutes, 0), maximumInterval)
}

// schedule starts the timer of a dossier, replacing the previous one.
func (service *Service) schedule(current *session.Session) {
	service.unschedule()
	minutes := service.interval(current)
	if minutes == 0 {
		return
	}
	stop := make(chan struct{})
	service.mutex.Lock()
	service.ticking = stop
	service.mutex.Unlock()
	go func() {
		ticker := time.NewTicker(time.Duration(minutes) * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if service.holder.Peek() == current && current.Online() == nil {
					service.launch(current, ScopeQuick)
				}
			}
		}
	}()
}

func (service *Service) unschedule() {
	service.mutex.Lock()
	defer service.mutex.Unlock()
	if service.ticking != nil {
		close(service.ticking)
		service.ticking = nil
	}
}
