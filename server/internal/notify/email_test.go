package notify

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/config"
	"picus/internal/incidents"
	"picus/internal/investigate"
	"picus/internal/jobs"
)

const smtpPassword = "s3cret-Pw-never-shown"

// emailSetup gives the service its email rules and a channel that sends to two addresses through smtp.
func emailSetup(t *testing.T, smtp *fakeSMTP, hourly int) Channel {
	t.Helper()
	setup(t)
	before := testService.cfg.Notifications.Email
	testService.cfg.Notifications.Email = config.EmailNotifications{UpdateWindow: 10 * time.Minute, PerRecipientHourly: hourly}
	t.Cleanup(func() { testService.cfg.Notifications.Email = before })
	if _, err := testPool.Exec(context.Background(), `TRUNCATE notify_email_threads`); err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(smtp.port())
	status, raw := api(t, "admin", "POST", "/api/v1/notify/channels", map[string]any{
		"name": fmt.Sprintf("邮件-%d", channelSeq.Add(1)), "kind": "email", "secret": smtpPassword,
		"email": map[string]any{"host": smtp.host(), "port": port, "security": "none", "username": "alerts@example.com",
			"from": "Picus <alerts@example.com>", "recipients": []string{"ops@example.com", "dba@example.com"}, "language": "zh-CN"},
	})
	mustStatus(t, 201, status, raw)
	if strings.Contains(string(raw), smtpPassword) {
		t.Fatal("the created channel answers with its password")
	}
	return decode[Channel](t, raw)
}

// cycleIncident stores an incident with an open alert cycle, as the incident service leaves them.
func cycleIncident(t *testing.T, title string) incidents.Change {
	t.Helper()
	ctx := context.Background()
	var id, cycle int64
	if err := testPool.QueryRow(ctx, `INSERT INTO incidents (group_key, title, description, severity, status, service, labels, started_at, last_seen_at)
		VALUES ($1, $2, '磁盘使用率 97%', 'P1', 'firing', 'db', '{}', now(), now()) RETURNING id`, "email:"+title, title).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := testPool.QueryRow(ctx, `INSERT INTO incident_alert_cycles (incident_id, status, trigger_count, opened_at, last_triggered_at)
		VALUES ($1, 'firing', 1, now(), now()) RETURNING id`, id).Scan(&cycle); err != nil {
		t.Fatal(err)
	}
	inc, err := incidents.CardIncident(ctx, testPool, id, cycle)
	if err != nil {
		t.Fatal(err)
	}
	return incidents.Change{Kind: incidents.ChangeCycleOpened, Incident: inc, Cycle: inc.Activity}
}

func flushEmail(t *testing.T) {
	t.Helper()
	if err := (&emailFlushWorker{service: testService}).Work(context.Background(), &jobs.Job[emailFlushArgs]{}); err != nil {
		t.Fatal(err)
	}
}

func waitMails(t *testing.T, smtp *fakeSMTP, n int) []receivedMail {
	t.Helper()
	waitFor(t, 15*time.Second, fmt.Sprintf("%d emails", n), func() bool { return len(smtp.received()) >= n })
	time.Sleep(200 * time.Millisecond) // nothing more should come
	got := smtp.received()
	if len(got) != n {
		t.Fatalf("%d emails, want %d", len(got), n)
	}
	return got
}

func TestEmailPasswordStaysOnTheServer(t *testing.T) {
	smtp := newFakeSMTP(t)
	channel := emailSetup(t, smtp, 20)
	status, raw := api(t, "admin", "GET", "/api/v1/notify/channels", nil)
	mustStatus(t, 200, status, raw)
	if strings.Contains(string(raw), smtpPassword) || !channel.HasSecret {
		t.Fatalf("channel list: %s", raw)
	}
	// Changing the settings without a password keeps the stored one.
	status, raw = api(t, "admin", "PUT", fmt.Sprintf("/api/v1/notify/channels/%d", channel.ID), map[string]any{
		"name": channel.Name, "email": map[string]any{"host": smtp.host(), "port": mustPort(smtp), "security": "none", "username": "alerts@example.com",
			"from": "alerts@example.com", "recipients": []string{"ops@example.com"}}})
	mustStatus(t, 200, status, raw)

	status, raw = api(t, "admin", "POST", fmt.Sprintf("/api/v1/notify/channels/%d/test", channel.ID), map[string]any{})
	mustStatus(t, 200, status, raw)
	mails := waitMails(t, smtp, 1)
	if mails[0].To[0] != "ops@example.com" || !strings.Contains(mails[0].subject(), "测试") {
		t.Fatalf("test email: %+v", mails[0])
	}
	smtp.mu.Lock()
	auths := smtp.auths
	smtp.mu.Unlock()
	if len(auths) != 1 || auths[0] != "alerts@example.com\x00"+smtpPassword {
		t.Fatalf("the stored password was not used: %q", auths)
	}
	status, raw = api(t, "admin", "GET", "/api/v1/notify/deliveries", nil)
	if status != 200 || strings.Contains(string(raw), smtpPassword) {
		t.Fatalf("deliveries: %s", raw)
	}

	status, raw = api(t, "admin", "POST", "/api/v1/notify/channels", map[string]any{"name": "坏邮件", "kind": "email",
		"email": map[string]any{"host": "smtp.example.com", "port": 587, "security": "starttls", "from": "nobody", "recipients": []string{"ops@example.com"}}})
	if status != 400 || !strings.Contains(string(raw), "notify.email_from_invalid") {
		t.Fatalf("bad sender: %d %s", status, raw)
	}
}

func mustPort(smtp *fakeSMTP) int { p, _ := strconv.Atoi(smtp.port()); return p }

func TestRenderEmailMarksWaivedChecks(t *testing.T) {
	const root = "数据库连接池耗尽"
	c := investigate.Concluded{ReportID: 7, IncidentID: 42, Status: investigate.StatusAwaitingReview, RootCause: root}
	ordinary := buildConclusion(c, "订单服务超时", "P2", "orders", "orders", "https://picus.example.com")
	c.SystemGaps = conclusionReviewGaps()
	review := buildConclusion(c, "订单服务超时", "P2", "orders", "orders", "https://picus.example.com")
	for _, tc := range []struct {
		lang, heading, label, reviewLabel, caveat string
	}{
		{"zh-CN", "调查结论", "根因", "根因（待人工复核）", conclusionReviewCaveat},
		{"zh-TW", "調查結論", "根因", "根因（待人工複核）", "排除第一候選 192.168.10.100 的依據未核驗"},
		{"en", "Investigation conclusion", "Root cause", "Root cause (needs review)", "The evidence for ruling out the top candidate 192.168.10.100 is not verified"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			subject, text, html := renderEmail(ordinary, tc.lang, time.UTC)
			if subject != "[Picus][P2] 订单服务超时" || !strings.HasPrefix(text, tc.heading+" · P2\n订单服务超时\n") ||
				!strings.Contains(text, "\n\n"+tc.label+": "+root) || !strings.Contains(html, ">"+tc.label+"</div>"+root+"</div>") ||
				!strings.Contains(html, "border-left:3px solid #4c3fb0") {
				t.Fatalf("ordinary email:\n%s\n%s\n%s", subject, text, html)
			}
			for _, body := range []string{text, html} {
				if strings.Contains(body, tc.reviewLabel) || strings.Contains(body, tc.caveat) {
					t.Errorf("ordinary email contains a review notice: %s", body)
				}
			}
			reviewSubject, text, html := renderEmail(review, tc.lang, time.UTC)
			if reviewSubject != subject || !strings.Contains(text, "\n\n"+tc.reviewLabel+": "+root+"\n"+tc.caveat) ||
				!strings.Contains(html, ">"+tc.reviewLabel+"</div>"+root+`<div style="color:#b7791f;margin-top:4px">`+tc.caveat+"</div>") ||
				!strings.Contains(html, "border-left:3px solid #b7791f") || !strings.Contains(html, "height:4px;background:#4c3fb0") ||
				strings.Contains(text, "\n\n"+tc.label+": ") || strings.Contains(html, ">"+tc.label+"</div>") {
				t.Errorf("review email:\n%s\n%s\n%s", reviewSubject, text, html)
			}
		})
	}
}

// One alert cycle is one thread per recipient: the first email sets the Message-ID, later ones reply to
// it with the same subject; more triggers within the window become one reply; the recovery is not held back.
func TestEmailThreadAndUpdateWindow(t *testing.T) {
	smtp := newFakeSMTP(t)
	emailSetup(t, smtp, 20)
	opened := cycleIncident(t, "数据库磁盘将满")
	commitChange(t, opened)
	mails := waitMails(t, smtp, 2)
	first := mails[0]
	root := first.Header.Get("Message-Id")
	if !strings.HasPrefix(root, fmt.Sprintf("<picus.")) || first.Header.Get("In-Reply-To") != "" ||
		!strings.Contains(first.subject(), "数据库磁盘将满") || !strings.Contains(first.subject(), "P1") {
		t.Fatalf("first email headers: %v", first.Header)
	}
	if !strings.Contains(first.Text, "磁盘使用率 97%") || !strings.Contains(first.HTML, "数据库磁盘将满") || !strings.Contains(first.HTML, "style=") {
		t.Fatalf("first email body:\n%s\n%s", first.Text, first.HTML)
	}
	if mails[1].Header.Get("Message-Id") == root {
		t.Fatal("two recipients share a Message-ID")
	}

	ctx := context.Background()
	for range 3 {
		if _, err := testPool.Exec(ctx, `UPDATE incident_alert_cycles SET trigger_count = trigger_count + 1 WHERE id = $1`, opened.Cycle.ID); err != nil {
			t.Fatal(err)
		}
		triggered := opened
		triggered.Kind = incidents.ChangeCycleTriggered
		commitChange(t, triggered)
	}
	flushEmail(t) // within the window: nothing
	waitMails(t, smtp, 2)

	if _, err := testPool.Exec(ctx, `UPDATE notify_email_threads SET last_sent_at = now() - interval '11 minutes'`); err != nil {
		t.Fatal(err)
	}
	flushEmail(t)
	mails = waitMails(t, smtp, 4)
	var update receivedMail
	for _, m := range mails[2:] {
		if m.To[0] == first.To[0] {
			update = m
		}
	}
	if update.Header.Get("In-Reply-To") != root || update.Header.Get("References") != root || update.subject() != first.subject() ||
		!strings.Contains(update.Text, "4") {
		t.Fatalf("update: %v\n%s", update.Header, update.Text)
	}
	flushEmail(t) // the pending mark was cleared
	waitMails(t, smtp, 4)

	// A resolve is only told once the cycle settles after the stability window; then at once.
	resolved := opened
	resolved.Kind = incidents.ChangeResolved
	commitChange(t, resolved)
	waitMails(t, smtp, 4)
	if _, err := testPool.Exec(ctx, `UPDATE incident_alert_cycles SET status = 'resolved', resolved_at = now() WHERE id = $1`, opened.Cycle.ID); err != nil {
		t.Fatal(err)
	}
	settled, err := incidents.CardIncident(ctx, testPool, opened.Incident.ID, opened.Cycle.ID)
	if err != nil {
		t.Fatal(err)
	}
	commitChange(t, incidents.Change{Kind: incidents.ChangeCycleSettled, Incident: settled, Cycle: settled.Activity})
	mails = waitMails(t, smtp, 6)
	for _, m := range mails[4:] {
		if m.Header.Get("In-Reply-To") == "" || m.subject() != first.subject() {
			t.Fatalf("recovery is not a reply in the thread: %v", m.Header)
		}
	}
}

func TestRetractedRecoveryIsRemovedFromQueuedDigests(t *testing.T) {
	smtp := newFakeSMTP(t)
	channel := emailSetup(t, smtp, 2)
	ctx := t.Context()
	// Hold both workers before hand-off, including one that may have
	// already read the original snapshot when the recovery is retracted.
	ops := sync.OnceFunc(testService.lockEmailRecipient("ops@example.com"))
	dba := sync.OnceFunc(testService.lockEmailRecipient("dba@example.com"))
	defer ops()
	defer dba()
	if _, err := testPool.Exec(ctx, `INSERT INTO notify_deliveries
		(channel_id, event, cycle_id, title, message, status, recipient) VALUES
		($1,'resolved',17,'撤回恢复','{}','held','ops@example.com'),
		($1,'created',17,'保留首报','{}','held','ops@example.com'),
		($1,'resolved',18,'保留恢复','{}','held','ops@example.com'),
		($1,'resolved',17,'撤回恢复','{}','held','dba@example.com')`, channel.ID); err != nil {
		t.Fatal(err)
	}
	flushEmail(t)
	if _, err := testPool.Exec(ctx, `UPDATE notify_deliveries SET status='retrying', attempts=1
		WHERE channel_id=$1 AND event='digest' AND recipient='ops@example.com'`, channel.ID); err != nil {
		t.Fatal(err)
	}
	commitChange(t, sampleChange(incidents.ChangeCycleRecoveryRetracted, 17))
	ops()
	dba()
	waitFor(t, 10*time.Second, "both digests to finish", func() bool {
		var n int
		return testPool.QueryRow(ctx, `SELECT count(*) FROM notify_deliveries WHERE channel_id=$1
			AND event='digest' AND status IN ('sent','skipped')`, channel.ID).Scan(&n) == nil && n == 2
	})
	got := waitMails(t, smtp, 1)[0]
	if len(got.To) != 1 || got.To[0] != "ops@example.com" || strings.Contains(got.Text+got.HTML, "撤回恢复") ||
		!strings.Contains(got.Text, "保留首报") || !strings.Contains(got.Text, "保留恢复") {
		t.Fatalf("unexpected digest to %v: %s", got.To, got.Text)
	}
	for _, d := range allDeliveries(t) {
		if d.Event == "digest" && ((d.Recipient == "ops@example.com" && d.Attempts != 2) ||
			(d.Recipient == "dba@example.com" && (d.Attempts != 0 || d.RetryBlockedReason != "recovery_retracted"))) {
			t.Fatalf("unexpected digest outcome: %+v", d)
		}
	}
}

func TestRetractLegacyDigestRecovery(t *testing.T) {
	channel := emailSetup(t, newFakeSMTP(t), 2)
	ctx := t.Context()
	// v0.1.6 stored neither digest_id on the original delivery nor a
	// cycle ID on the recovery in the retrying digest.
	const old = `{"event":"digest","digest":[
		{"event":"resolved","title":"恢复","link":"/a"},
		{"event":"resolved","title":"恢复","link":"/b"},
		{"event":"created","title":"恢复","link":"/a"},
		{"event":"resolved","title":"恢复","link":"/a","incident":{"activity":{"id":19}}}]}`
	if _, err := testPool.Exec(ctx, `INSERT INTO notify_deliveries
			(channel_id,event,cycle_id,title,message,status,recipient,attempts) VALUES
		($1,'resolved',17,'恢复','{"link":"/a"}','digested','OPS@example.com',0),
		($1,'digest',NULL,'合并',$2,'retrying','ops@example.com',1),
		($1,'digest',NULL,'合并',$2,'retrying','dba@example.com',1)`, channel.ID, old); err != nil {
		t.Fatal(err)
	}
	commitChange(t, sampleChange(incidents.ChangeCycleRecoveryRetracted, 17))
	var ok bool
	if err := testPool.QueryRow(ctx, `SELECT count(*)=2 AND bool_and(
		status='retrying' AND attempts=1 AND CASE WHEN recipient='ops@example.com'
			THEN jsonb_array_length(message->'digest')=3
				AND message #>> '{digest,0,link}'='/b' AND message #>> '{digest,1,event}'='created'
				AND message #>> '{digest,2,incident,activity,id}'='19'
			ELSE message=$2::jsonb END)
		FROM notify_deliveries WHERE channel_id=$1 AND event='digest'`, channel.ID, old).Scan(&ok); err != nil || !ok {
		t.Fatalf("legacy digest retraction changed unrelated notices or retry state: %v", err)
	}
}

func TestRetractAmbiguousLegacyDigestRecovery(t *testing.T) {
	channel := emailSetup(t, newFakeSMTP(t), 2)
	ctx := t.Context()
	// Without a public URL two cycles can have identical entries. Even with
	// a link, a second copy may belong to an already sent digest.
	const shared = `{"event":"digest","digest":[
		{"event":"resolved","title":"恢复","link":""},
		{"event":"resolved","title":"恢复","link":""}]}`
	const single = `{"event":"digest","digest":[{"event":"resolved","title":"恢复","link":"/a"}]}`
	if _, err := testPool.Exec(ctx, `INSERT INTO notify_deliveries
			(channel_id,event,cycle_id,title,message,status,recipient,attempts) VALUES
		($1,'resolved',17,'恢复','{"link":""}','digested','ops@example.com',0),
		($1,'resolved',18,'恢复','{"link":""}','digested','ops@example.com',0),
		($1,'digest',NULL,'合并',$2,'retrying','ops@example.com',1),
		($1,'resolved',17,'恢复','{"link":"/a"}','digested','dba@example.com',0),
		($1,'digest',NULL,'合并',$3,'sent','dba@example.com',1),
		($1,'digest',NULL,'合并',$3,'retrying','dba@example.com',1),
		($1,'resolved',17,'恢复','{"link":"/a"}','digested','ops@example.com',0),
		($1,'resolved',18,'恢复','{"link":"/a"}','digested','ops@example.com',0),
		($1,'digest',NULL,'合并',$3,'retrying','ops@example.com',1)`, channel.ID, shared, single); err != nil {
		t.Fatal(err)
	}
	commitChange(t, sampleChange(incidents.ChangeCycleRecoveryRetracted, 17))
	var ok bool
	if err := testPool.QueryRow(ctx, `SELECT count(*)=4 AND bool_and(attempts=1 AND retry_blocked_reason='')
		AND count(*) FILTER (WHERE status='retrying' AND message=$2::jsonb)=1
		AND count(*) FILTER (WHERE status='retrying' AND message=$3::jsonb)=2
		AND count(*) FILTER (WHERE status='sent' AND message=$3::jsonb)=1
		FROM notify_deliveries WHERE channel_id=$1 AND event='digest'`, channel.ID, shared, single).Scan(&ok); err != nil || !ok {
		t.Fatalf("retracting one cycle changed an ambiguous legacy digest: %v", err)
	}
}

func TestDigestCannotSpendAnInFlightMailSlot(t *testing.T) {
	smtp := newFakeSMTP(t)
	channel := emailSetup(t, smtp, 1)
	release := make(chan struct{})
	ack := sync.OnceFunc(func() { close(release) })
	defer ack()
	smtp.mu.Lock()
	smtp.beforeAck = release
	smtp.mu.Unlock()
	commitChange(t, cycleIncident(t, "SMTP in flight"))
	waitFor(t, 10*time.Second, "mail waiting for SMTP acknowledgement", func() bool { return len(smtp.received()) > 0 })
	recipient := smtp.received()[0].To[0]
	var heldID int64
	if err := testPool.QueryRow(t.Context(), `INSERT INTO notify_deliveries
		(channel_id,event,title,message,status,recipient)
		VALUES ($1,'created','held mail','{}','held',$2) RETURNING id`, channel.ID, recipient).Scan(&heldID); err != nil {
		t.Fatal(err)
	}
	flushEmail(t)
	var status string
	if err := testPool.QueryRow(t.Context(), `SELECT status FROM notify_deliveries WHERE id=$1`, heldID).Scan(&status); err != nil || status != "held" {
		t.Fatalf("digest spent the in-flight slot: status=%s, err=%v", status, err)
	}
	ack()
	waitFor(t, 10*time.Second, "both reservations converted to sent mail", func() bool {
		var n int
		return testPool.QueryRow(t.Context(), `SELECT count(*) FROM notify_deliveries WHERE channel_id=$1 AND status='sent' AND email_reserved_until IS NULL`, channel.ID).Scan(&n) == nil && n == 2
	})
}

func TestWorkflowMailDoesNotSpendAlertQuota(t *testing.T) {
	smtp := newFakeSMTP(t)
	channel := emailSetup(t, smtp, 1)
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := testService.SendTo(ctx, tx, Outgoing{
		ChannelID: channel.ID, Title: "工作流日报", Text: "日报已生成", Actor: "admin", Origin: "workflow",
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	waitForBoth := func(event, status string) {
		t.Helper()
		waitFor(t, 10*time.Second, event+" "+status, func() bool {
			var n int
			return testPool.QueryRow(ctx, `SELECT count(DISTINCT recipient) FROM notify_deliveries
				WHERE channel_id=$1 AND event=$2 AND status=$3`, channel.ID, event, status).Scan(&n) == nil && n == 2
		})
	}
	waitForBoth("workflow", "sent")
	commitChange(t, cycleIncident(t, "首封告警"))
	waitForBoth("created", "sent")
	commitChange(t, cycleIncident(t, "超限告警"))
	waitForBoth("created", "held")
	waitMails(t, smtp, 4) // two recipients × (one workflow + one alert)
}

// Past the hourly cap an email is held, and goes out later in one summary.
func TestEmailRecipientCapAndDigest(t *testing.T) {
	smtp := newFakeSMTP(t)
	emailSetup(t, smtp, 2)
	for _, title := range []string{"甲告警", "乙告警", "丙告警"} {
		commitChange(t, cycleIncident(t, title))
		time.Sleep(300 * time.Millisecond)
	}
	waitMails(t, smtp, 4) // two recipients × two alerts
	waitFor(t, 10*time.Second, "the third alert to be held", func() bool {
		held := 0
		for _, d := range allDeliveries(t) {
			if d.Status == "held" {
				held++
			}
		}
		return held == 2
	})

	// Which alert a recipient's cap holds depends on the order its deliveries finish in, so each
	// recipient's summary is checked against the alert held for that recipient.
	heldTitle := map[string]string{}
	for _, d := range allDeliveries(t) {
		if d.Status == "held" {
			heldTitle[d.Recipient] = d.Title
		}
	}
	flushEmail(t) // the hour is still full
	waitMails(t, smtp, 4)
	if _, err := testPool.Exec(context.Background(), `UPDATE notify_deliveries SET sent_at = now() - interval '2 hours' WHERE status = 'sent'`); err != nil {
		t.Fatal(err)
	}
	flushEmail(t)
	mails := waitMails(t, smtp, 6)
	for _, m := range mails[4:] {
		if len(m.To) != 1 || heldTitle[m.To[0]] == "" || !strings.Contains(m.Text, heldTitle[m.To[0]]) {
			t.Fatalf("summary to %v does not list the alert held for it (%v):\n%s", m.To, heldTitle, m.Text)
		}
	}
	for _, d := range allDeliveries(t) {
		if d.Status == "held" {
			t.Fatalf("still held after the summary: %+v", d)
		}
	}
}

// A refused send is retried until it goes out.
func TestEmailSendIsRetried(t *testing.T) {
	smtp := newFakeSMTP(t)
	smtp.failNext = 1
	emailSetup(t, smtp, 20)
	commitChange(t, cycleIncident(t, "重试告警"))
	waitMails(t, smtp, 2)
	waitFor(t, 10*time.Second, "both deliveries to be sent", func() bool {
		attempts, sent := 0, 0
		for _, d := range allDeliveries(t) {
			attempts += d.Attempts
			if d.Status == "sent" {
				sent++
			}
		}
		return sent == 2 && attempts == 3
	})
}

func TestSuppressedRemindersAreNotReplayed(t *testing.T) {
	smtp := newFakeSMTP(t)
	channel := emailSetup(t, smtp, 1)
	usePolicies(t, windowPolicies(channel.Name, muteInPast))
	opened := cycleIncident(t, "静默中的磁盘告警")
	commitChange(t, opened)
	waitMails(t, smtp, 2)

	ctx := t.Context()
	if _, err := testPool.Exec(ctx, `INSERT INTO incident_alerts
		(incident_id, fingerprint, status, starts_at, suppressed_at)
		VALUES ($1, 'disk', 'firing', now(), now())`, opened.Incident.ID); err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, state := range []string{"pending", "muted", "held"} {
		var id int64
		if err := testPool.QueryRow(ctx, `INSERT INTO notify_deliveries
			(channel_id, event, incident_id, cycle_id, title, message, status, recipient)
			VALUES ($1, 'updated', $2, $3, 'old reminder', '{}', $4, 'ops@example.com') RETURNING id`,
			channel.ID, opened.Incident.ID, opened.Cycle.ID, state).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[state] = id
	}
	worker := &sendWorker{service: testService}
	job := &jobs.Job[sendArgs]{Args: sendArgs{DeliveryID: ids["pending"]}}
	if err := worker.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	tick(t)
	if _, err := testPool.Exec(ctx, `UPDATE notify_email_threads
		SET pending_since = now(), last_sent_at = now() - interval '11 minutes'
		WHERE cycle_id = $1`, opened.Cycle.ID); err != nil {
		t.Fatal(err)
	}
	// The recipient is still at the hourly cap when the held reminder is skipped.
	flushEmail(t)
	var pending int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM notify_email_threads
		WHERE cycle_id = $1 AND pending_since IS NOT NULL`, opened.Cycle.ID).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("pending email updates = %d, err = %v", pending, err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE incident_alerts SET suppressed_at = NULL WHERE incident_id = $1`, opened.Incident.ID); err != nil {
		t.Fatal(err)
	}
	tick(t)
	if _, err := testPool.Exec(ctx, `UPDATE notify_deliveries SET sent_at = now() - interval '2 hours'
		WHERE channel_id = $1 AND status = 'sent'`, channel.ID); err != nil {
		t.Fatal(err)
	}
	flushEmail(t)
	if err := worker.Work(ctx, job); err != nil {
		t.Fatal(err)
	}
	for initial, id := range ids {
		var status string
		if err := testPool.QueryRow(ctx, `SELECT status FROM notify_deliveries WHERE id = $1`, id).Scan(&status); err != nil || status != "skipped" {
			t.Fatalf("delivery initially %s: status = %q, err = %v", initial, status, err)
		}
	}
	waitMails(t, smtp, 2)
}
