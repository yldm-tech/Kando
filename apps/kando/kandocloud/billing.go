package kandocloud

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// The codes of the *Error Checkout gives when the account already has what the plan buys: CodePlusActive for the monthly plan on, CodeLifetimeOwned for Kando Plus lifetime owned.
const (
	CodePlusActive    = "plus_active"
	CodeLifetimeOwned = "lifetime_owned"
)

// errNoCheckout is a checkout answer without an address.
var errNoCheckout = errors.New("kandocloud: the checkout's answer has no address")

// Checkout has Kando Cloud start, or resume, the account's checkout of plan, PlanMonthly or PlanLifetime, with POST /v1/billing/checkout, and gives the address of the hosted page where it is paid, which comes back to the account site (Config.AccountSite) once it is paid or abandoned. An account that already has what plan buys gets an *Error with Status 409 and CodePlusActive or CodeLifetimeOwned (Owned).
func Checkout(ctx context.Context, s *Session, plan string) (string, error) {
	body, err := json.Marshal(struct {
		Plan string `json:"plan"`
	}{plan})
	if err != nil {
		return "", err
	}
	var answer struct {
		URL string `json:"url"`
	}
	if err := s.send(ctx, http.MethodPost, "/v1/billing/checkout", body, &answer); err != nil {
		return "", err
	}
	link := strings.TrimSpace(answer.URL)
	if link == "" {
		return "", errNoCheckout
	}
	return link, nil
}

// Owned reports whether err is Checkout's answer that the account already has what the plan buys.
func Owned(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusConflict && (e.Code == CodePlusActive || e.Code == CodeLifetimeOwned)
}
