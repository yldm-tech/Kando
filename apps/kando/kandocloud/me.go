package kandocloud

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Me is the signed-in account as GET /v1/me says: its id, its name and its email, either of which may be "".
type Me struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// FetchMe asks Kando Cloud who the session's account is.
func FetchMe(ctx context.Context, s *Session) (Me, error) {
	var m Me
	if err := s.get(ctx, "/v1/me", &m); err != nil {
		return Me{}, err
	}
	m.Name, m.Email = strings.TrimSpace(m.Name), strings.TrimSpace(m.Email)
	return m, nil
}

// Plus is the account's Kando Plus as GET /v1/me/plus says. An account that never had it is Active false with zeros and no dates.
type Plus struct {
	Active   bool
	PlanName string
	// RenewsAt is when an auto-renewing subscription renews, zero while it will not. ExpiresAt is the end of the current paid period, or of the last one once it ended; GraceUntil the end of the 7 days after it in which Kando Hosted only reads, lists and deletes; DeleteAt when Kando Cloud deletes what Kando Hosted keeps. Each is zero when Kando Cloud does not say.
	RenewsAt, ExpiresAt, GraceUntil, DeleteAt time.Time
	Allowance                                 Allowance
	Hosted                                    Usage
	// ManageURL is where the subscription is managed, "" while there is none to manage; PayURL where the next period's raised invoice is paid, "" unless one is due; SubscriptionStatus the subscription's state (pending, active, past_due, canceled, completed), "" without one.
	ManageURL, PayURL, SubscriptionStatus string
	// Offer is the plan the account can buy, nil while it has Plus or nothing is on sale.
	Offer *Offer
}

// Grace reports whether Plus ended and the grace after it still runs at now.
func (p Plus) Grace(now time.Time) bool {
	return !p.Active && !p.GraceUntil.IsZero() && now.Before(p.GraceUntil)
}

// Ended reports whether Plus ended and its grace ran out by now.
func (p Plus) Ended(now time.Time) bool {
	return !p.Active && !p.GraceUntil.IsZero() && !now.Before(p.GraceUntil)
}

// PastDue reports whether the subscription's payment failed and Kando Cloud gave up on it.
func (p Plus) PastDue() bool { return p.SubscriptionStatus == "past_due" }

// HostedFull reports whether Kando Hosted is full: what it uses reached its quota.
func (p Plus) HostedFull() bool {
	return p.Hosted.QuotaBytes > 0 && p.Hosted.UsedBytes >= p.Hosted.QuotaBytes
}

// Allowance is the period's AI allowance in US dollars of upstream cost, and when it resets, zero when Kando Cloud does not say.
type Allowance struct {
	TotalUSD, UsedUSD float64
	ResetsAt          time.Time
}

// Exhausted reports whether the allowance is used up.
func (a Allowance) Exhausted() bool { return a.TotalUSD > 0 && a.UsedUSD >= a.TotalUSD }

// LeftUSD is what is left of the allowance, never below zero.
func (a Allowance) LeftUSD() float64 { return max(a.TotalUSD-a.UsedUSD, 0) }

// Usage is Kando Hosted's quota and what it uses, in bytes.
type Usage struct {
	QuotaBytes int64 `json:"quota_bytes"`
	UsedBytes  int64 `json:"used_bytes"`
}

// Offer is the plan on sale: its price per period as a decimal string in Currency, the period (IntervalCount IntervalUnits, as 1 month), the AI allowance per period in US dollars and Kando Hosted's quota.
type Offer struct {
	Price            string  `json:"price"`
	Currency         string  `json:"currency"`
	IntervalUnit     string  `json:"interval_unit"`
	IntervalCount    int     `json:"interval_count"`
	AllowanceUSD     float64 `json:"allowance_usd"`
	HostedQuotaBytes int64   `json:"hosted_quota_bytes"`
}

// PriceDisplay is the price as the page shows it: $4.99 in US dollars, else 4.99 EUR; "" when the price does not read as a number.
func (o Offer) PriceDisplay() string {
	if _, err := strconv.ParseFloat(o.Price, 64); err != nil || o.Price == "" {
		return ""
	}
	cur := strings.ToUpper(strings.TrimSpace(o.Currency))
	if cur == "" || cur == "USD" {
		return "$" + o.Price
	}
	return o.Price + " " + cur
}

// Period is the offer's billing period as the page words it, "month" or "year", and "" for any other, which the page then does not name.
func (o Offer) Period() string {
	switch {
	case o.IntervalUnit == "month" && o.IntervalCount <= 1:
		return "month"
	case o.IntervalUnit == "year" && o.IntervalCount <= 1, o.IntervalUnit == "month" && o.IntervalCount == 12:
		return "year"
	}
	return ""
}

// plusAnswer is GET /v1/me/plus's answer as it comes.
type plusAnswer struct {
	Active     bool       `json:"active"`
	PlanName   string     `json:"plan_name"`
	RenewsAt   *time.Time `json:"renews_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	GraceUntil *time.Time `json:"grace_until"`
	DeleteAt   *time.Time `json:"delete_at"`
	Allowance  struct {
		TotalUSD float64    `json:"total_usd"`
		UsedUSD  float64    `json:"used_usd"`
		ResetsAt *time.Time `json:"resets_at"`
	} `json:"allowance"`
	Hosted             Usage   `json:"hosted"`
	ManageURL          *string `json:"manage_url"`
	PayURL             *string `json:"pay_url"`
	SubscriptionStatus *string `json:"subscription_status"`
	Offer              *Offer  `json:"offer"`
}

// FetchPlus asks Kando Cloud for the Kando Plus of the session's account.
func FetchPlus(ctx context.Context, s *Session) (Plus, error) {
	var a plusAnswer
	if err := s.get(ctx, "/v1/me/plus", &a); err != nil {
		return Plus{}, err
	}
	if a.Allowance.TotalUSD < 0 || a.Allowance.UsedUSD < 0 || a.Hosted.QuotaBytes < 0 || a.Hosted.UsedBytes < 0 {
		return Plus{}, fmt.Errorf("kandocloud: Kando Plus's answer has a negative amount")
	}
	p := Plus{
		Active: a.Active, PlanName: strings.TrimSpace(a.PlanName),
		RenewsAt: when(a.RenewsAt), ExpiresAt: when(a.ExpiresAt), GraceUntil: when(a.GraceUntil), DeleteAt: when(a.DeleteAt),
		Allowance: Allowance{TotalUSD: a.Allowance.TotalUSD, UsedUSD: a.Allowance.UsedUSD, ResetsAt: when(a.Allowance.ResetsAt)},
		Hosted:    a.Hosted,
		ManageURL: text(a.ManageURL), PayURL: text(a.PayURL), SubscriptionStatus: text(a.SubscriptionStatus),
	}
	if a.Offer != nil && !a.Active {
		p.Offer = a.Offer
	}
	return p, nil
}

func when(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}
