package jiratest

import "time"

// Sample is a made-up project to try Zunft with: the payments team's billing-api and
// ledger-api, as in the sample repository payments-deploy. Finished issues carry the kind of
// lessons worth keeping; others are in progress or open.
func Sample() Project {
	day := func(month, d, hour int) time.Time {
		return time.Date(2026, time.Month(month), d, hour, 0, 0, 0, time.UTC)
	}
	at := func(t time.Time) *time.Time { return &t }
	lena, jonas, mira := "Lena Hoffmann", "Jonas Weber", "Mira Schulz"
	done := func(is Issue, resolution string, resolved time.Time) Issue {
		is.Status, is.Category, is.Resolution, is.Resolved = "Done", "done", resolution, at(resolved)
		if is.Updated.IsZero() {
			is.Updated = resolved
		}
		return is
	}
	open := func(is Issue, status, category string) Issue {
		is.Status, is.Category = status, category
		if is.Updated.IsZero() {
			is.Updated = is.Created.Add(48 * time.Hour)
		}
		return is
	}
	issues := []Issue{
		open(Issue{
			ID: "10001", Key: "PAY-1", Type: "Epic", Priority: "High", Summary: "Ledger reliability",
			Description: "Postings to the ledger must never be lost or doubled, also when ledger-api is slow or restarts.",
			Components:  []string{"Ledger"}, Reporter: mira, Created: day(3, 2, 9),
		}, "In Progress", "indeterminate"),
		done(Issue{
			ID: "10002", Key: "PAY-2", Type: "Epic", Priority: "Medium", Summary: "Invoice PDF export",
			Description: "Customers download their invoices as PDF from the portal.",
			Components:  []string{"Billing"}, Reporter: mira, Created: day(1, 12, 10),
		}, "Done", day(4, 30, 16)),
		done(Issue{
			ID: "10101", Key: "PAY-101", Type: "Story", Priority: "High", Epic: "PAY-1",
			Summary:     "billing-api: time out ledger calls after 2 s",
			Description: "h3. Problem\nUnder month-end load ledger-api answers with a p99 of about 4 s. billing-api waits without a timeout, its request threads fill up and the portal shows errors.\n\nh3. Change\n* Client timeout of 2 s on every call to ledger-api\n* 2 retries with jitter for timeouts and 503\n* Every posting carries an {{Idempotency-Key}} header",
			Components:  []string{"Billing", "Ledger"}, Labels: []string{"reliability"}, Assignee: jonas, Reporter: mira,
			Links: []Link{{Outward: "relates to", Inward: "relates to", Key: "PAY-117"}},
			Comments: []Comment{
				{Author: jonas, Created: day(3, 9, 11), Body: "In staging, the retries without Idempotency-Key created double postings: ledger-api only deduplicates postings that carry the header. Header added, retries are safe now."},
				{Author: lena, Created: day(3, 10, 15), Body: "Checked the dashboards after the rollout: no more thread pool exhaustion during the batch."},
			},
			Created: day(3, 3, 9),
		}, "Done", day(3, 10, 16)),
		done(Issue{
			ID: "10104", Key: "PAY-104", Type: "Bug", Priority: "High",
			Summary:     "Rounding error in VAT for invoices with many lines",
			Description: "Invoices with more than about 40 lines show a VAT total one cent off from the sum of the lines.",
			Components:  []string{"Billing"}, Assignee: lena, Reporter: mira,
			Comments: []Comment{
				{Author: lena, Created: day(2, 4, 10), Body: "Cause: the VAT was summed as float64 and rounded once per invoice. Fixed: amounts are int64 cents everywhere, and VAT is rounded half-even per line, then summed."},
				{Author: mira, Created: day(2, 4, 14), Body: "Finance confirmed: our accounting requires rounding per line, not per invoice. Please keep it that way."},
			},
			Created: day(2, 2, 8),
		}, "Done", day(2, 5, 12)),
		done(Issue{
			ID: "10108", Key: "PAY-108", Type: "Story", Priority: "Medium",
			Summary:     "Move billing-api to the payments namespace",
			Description: "billing-api still runs in default. Move it next to ledger-api in payments.",
			Components:  []string{"Billing"}, Assignee: jonas, Reporter: jonas,
			Comments: []Comment{
				{Author: jonas, Created: day(2, 19, 9), Body: "Done. Note: ledger-api's NetworkPolicy only admits traffic from the payments namespace, so jobs elsewhere have to go through billing-api's API instead of calling ledger-api."},
			},
			Created: day(2, 16, 9),
		}, "Done", day(2, 19, 10)),
		done(Issue{
			ID: "10112", Key: "PAY-112", Type: "Bug", Priority: "Medium",
			Summary:     "Ledger tests fail on CI runners without Docker",
			Description: "go test ./... fails on the shared runners: the ledger tests start Postgres with testcontainers.",
			Components:  []string{"Ledger"}, Assignee: lena, Reporter: lena,
			Comments: []Comment{
				{Author: lena, Created: day(3, 18, 10), Body: "Decision: the ledger integration tests carry the build tag integration. go test ./... runs the unit tests only; make test runs both and needs Docker. The CI job for ledger-api runs on the Docker runners."},
			},
			Created: day(3, 17, 9),
		}, "Done", day(3, 18, 11)),
		open(Issue{
			ID: "10117", Key: "PAY-117", Type: "Story", Priority: "High", Epic: "PAY-1",
			Summary:     "Idempotency for invoice creation",
			Description: "Creating an invoice twice (double click, retried request) creates two invoices. Accept an Idempotency-Key on POST /invoices, as ledger-api does for postings.",
			Components:  []string{"Billing"}, Assignee: jonas, Reporter: mira, Created: day(11, 20, 9),
			Updated:  day(12, 4, 14),
			Comments: []Comment{{Author: jonas, Created: day(12, 4, 14), Body: "Keys are kept 24 h in Postgres, same as ledger-api."}},
		}, "In Progress", "indeterminate"),
		done(Issue{
			ID: "10120", Key: "PAY-120", Type: "Bug", Priority: "High",
			Summary:     "billing-api memory grows during the month-end batch",
			Description: "billing-api's memory climbs to 3 GB during the month-end batch and the pod is OOM-killed.",
			Components:  []string{"Billing"}, Assignee: lena, Reporter: lena,
			Comments: []Comment{
				{Author: lena, Created: day(5, 2, 9), Body: "The batch loads every open invoice at once. Not fixing it inside billing-api: the month-end batch moves out into its own CronJob, which reads invoices in pages of 500."},
				{Author: jonas, Created: day(5, 6, 16), Body: "CronJob billing-month-end is live; billing-api stays under 400 MB."},
			},
			Created: day(5, 1, 8),
		}, "Won't Fix", day(5, 6, 17)),
		done(Issue{
			ID: "10123", Key: "PAY-123", Type: "Task", Priority: "Medium",
			Summary:     "Pin the billing-api image tag in payments-deploy",
			Description: "A new image pushed as latest was rolled out by a node restart, without anyone deploying it.",
			Components:  []string{"Billing"}, Assignee: jonas, Reporter: lena,
			Comments: []Comment{
				{Author: jonas, Created: day(6, 3, 11), Body: "The manifests in payments-deploy now use the git SHA as the image tag, never latest. Renovate opens the pull requests that bump them."},
			},
			Created: day(6, 2, 10),
		}, "Done", day(6, 3, 12)),
		open(Issue{
			ID: "10125", Key: "PAY-125", Type: "Story", Priority: "Medium",
			Summary:     "Readiness probe for billing-api",
			Description: "billing-api gets traffic before its connection pool to ledger-api is up. Add a readiness probe on /ready.",
			Components:  []string{"Billing"}, Reporter: lena, Created: day(11, 28, 9),
		}, "To Do", "new"),
		open(Issue{
			ID: "10126", Key: "PAY-126", Type: "Story", Priority: "Medium",
			Summary:     "Memory limits for billing-api and ledger-api",
			Description: "Neither deployment has a memory limit. Set requests and limits from the last 30 days of usage.",
			Components:  []string{"Billing", "Ledger"}, Reporter: mira, Created: day(12, 1, 9),
		}, "To Do", "new"),
		done(Issue{
			ID: "10130", Key: "PAY-130", Type: "Story", Priority: "Medium", Epic: "PAY-2",
			Summary:     "Render invoices as PDF",
			Description: "Render the invoice view as PDF in billing-api, with the layout finance approved.",
			Components:  []string{"Billing"}, Assignee: lena, Reporter: mira,
			Comments: []Comment{
				{Author: lena, Created: day(4, 14, 10), Body: "Rendering happens in billing-api with the Go PDF library we already use for reports; no headless browser in the image."},
			},
			Created: day(4, 1, 9),
		}, "Done", day(4, 15, 15)),
		done(Issue{
			ID: "10131", Key: "PAY-131", Type: "Bug", Priority: "High", Epic: "PAY-2",
			Summary:     "PDF export times out for invoices with more than 500 lines",
			Description: "The portal shows a 504 for large invoices.",
			Components:  []string{"Billing"}, Assignee: lena, Reporter: jonas,
			Comments: []Comment{
				{Author: lena, Created: day(4, 28, 11), Body: "The ingress cuts requests at 60 s. Invoices with more than 200 lines are now rendered asynchronously, and the customer gets an email with the link. Small ones stay synchronous."},
			},
			Created: day(4, 27, 9),
		}, "Done", day(4, 30, 15)),
		open(Issue{
			ID: "10135", Key: "PAY-135", Type: "Story", Priority: "High", Epic: "PAY-1",
			Summary:     "Alert on ledger posting lag",
			Description: "Alert when ledger_posting_lag_seconds stays above 300 for 5 minutes.",
			Components:  []string{"Ledger"}, Assignee: lena, Reporter: mira, Created: day(12, 2, 9),
		}, "In Progress", "indeterminate"),
		open(Issue{
			ID: "10138", Key: "PAY-138", Type: "Bug", Priority: "Medium",
			Summary:     "Duplicate webhook deliveries from the payment provider",
			Description: "The provider sometimes delivers the same payment webhook twice within a second; we book the payment twice.",
			Components:  []string{"Billing"}, Reporter: jonas, Created: day(12, 3, 16),
			Links: []Link{{Outward: "relates to", Inward: "relates to", Key: "PAY-117"}},
		}, "To Do", "new"),
		done(Issue{
			ID: "10140", Key: "PAY-140", Type: "Task", Priority: "Medium",
			Summary:     "Rotate the ledger database credentials",
			Description: "Yearly rotation.",
			Components:  []string{"Ledger"}, Assignee: jonas, Reporter: mira,
			Comments: []Comment{
				{Author: jonas, Created: day(9, 8, 10), Body: "Rotated in Vault; ExternalSecrets synced the secret within a minute. ledger-api reads its credentials only at start, so it needed a rollout restart afterwards."},
			},
			Created: day(9, 1, 9),
		}, "Done", day(9, 8, 11)),
		done(Issue{
			ID: "10142", Key: "PAY-142", Type: "Story", Priority: "High",
			Summary:     "Retry failed payouts",
			Description: "Payouts the bank API rejects are lost today. Retry them.",
			Components:  []string{"Billing"}, Assignee: jonas, Reporter: mira,
			Comments: []Comment{
				{Author: mira, Created: day(10, 6, 9), Body: "Agreed with the bank: retry at most 5 times, exponential backoff capped at 1 h. After that the payout goes to the manual review queue."},
				{Author: jonas, Created: day(10, 9, 15), Body: "Don't retry 4xx answers from the bank API, except 429: they don't succeed later and count against our daily limit."},
			},
			Created: day(10, 5, 9),
		}, "Done", day(10, 12, 14)),
		open(Issue{
			ID: "10145", Key: "PAY-145", Type: "Sub-task", Priority: "High", Parent: "PAY-117",
			Summary:     "Clean up expired idempotency keys",
			Description: "Delete keys older than 24 h, every hour.",
			Components:  []string{"Billing"}, Reporter: jonas, Created: day(12, 4, 15),
		}, "To Do", "new"),
		done(Issue{
			ID: "10150", Key: "PAY-150", Type: "Bug", Priority: "Low",
			Summary:     "Invoice numbers are skipped",
			Description: "Invoice INV-2026-004711 is followed by INV-2026-004713.",
			Components:  []string{"Billing"}, Assignee: lena, Reporter: mira,
			Comments: []Comment{
				{Author: lena, Created: day(7, 14, 10), Body: "Gaps are expected: invoice numbers come from a Postgres sequence, and a rolled-back transaction skips its value."},
				{Author: mira, Created: day(7, 15, 9), Body: "Finance confirmed gaps are fine legally, as long as numbers are unique and increasing."},
			},
			Created: day(7, 13, 9),
		}, "Cannot Reproduce", day(7, 15, 10)),
	}
	return Project{ID: "10000", Key: "PAY", Name: "Payments", Components: []string{"Billing", "Ledger"}, Issues: issues}
}
