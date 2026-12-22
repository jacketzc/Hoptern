package main

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

// Compare immutable queue snapshots. A batch is finished only when all its
// tasks have settled. A pure cancellation produces no completion notice.
func completions(tasks []transfer.Task, mode string) map[string]bool {
	done := map[string]bool{}
	if mode == "off" {
		return done
	}
	pending := map[string]bool{}
	for _, t := range tasks {
		if mode == "file" {
			if !t.Directory && t.State == transfer.Completed {
				done[t.ID] = true
			}
		} else if t.State == transfer.Completed {
			done[t.Batch] = true
		} else if t.State != transfer.Canceled {
			pending[t.Batch] = true
		}
	}
	for id := range pending {
		delete(done, id)
	}
	return done
}

func (a *app) notifyTransfers(before, after []transfer.Task) {
	mode := a.data.Settings.Notifications
	if mode != "batch" && mode != "file" {
		return
	}
	done := completions(after, mode)
	if len(done) == 0 {
		return
	}
	for id := range completions(before, mode) {
		delete(done, id)
	}
	if len(done) == 0 {
		return
	}
	format := a.tr("已完成 %d 批传输", "Transfer batches finished · %d")
	if mode == "file" {
		format = a.tr("已传输 %d 个文件", "Files transferred · %d")
	}
	text := fmt.Sprintf(format, len(done))
	if a.w == nil || !mygo.NotificationsSupported() {
		a.notice.Set(message{text: text})
		return
	}
	// No host or path information goes to a desktop or lock screen.
	a.jobs.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if mygo.NewNotification(mygo.NotificationOptions{ID: "hoptern-transfers", Title: "Hoptern", Body: text}).ShowContext(ctx) != nil {
			a.post(func() { a.notice.Set(message{text: text}) })
		}
	})
}
