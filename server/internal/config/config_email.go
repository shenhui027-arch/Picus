package config

import "time"

// EmailNotifications keeps the email channel from flooding people. One alert cycle is one email thread;
// within it only the key moments (the alert, its conclusion, its recovery) go out at once.
type EmailNotifications struct {
	// UpdateWindow: further triggers of an alert are told at most once per window, in one reply that
	// carries the latest count. Key moments are never held back.
	UpdateWindow time.Duration `yaml:"update_window"`
	// PerRecipientHourly caps the emails one address gets in an hour; what is held back goes out as one
	// summary email when the hour allows.
	PerRecipientHourly int `yaml:"per_recipient_hourly"`
}

func defaultEmailNotifications() EmailNotifications {
	return EmailNotifications{UpdateWindow: 10 * time.Minute, PerRecipientHourly: 20}
}

func (e EmailNotifications) check(bad func(string, ...any)) {
	if e.UpdateWindow <= 0 {
		bad("notifications.email.update_window 应大于 0：%s", e.UpdateWindow)
	}
	if e.PerRecipientHourly < 1 {
		bad("notifications.email.per_recipient_hourly 至少为 1：%d", e.PerRecipientHourly)
	}
}
