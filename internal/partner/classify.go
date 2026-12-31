package partner

import (
	"context"
	"errors"
	"net"
	"reflect"
)

// Outcome is the classification of one partner call. The circuit breaker in a
// later change uses these values; this package only names them.
type Outcome string

const (
	OutcomeSuccess  Outcome = "success"
	OutcomeError    Outcome = "error"
	OutcomeTimeout  Outcome = "timeout"
	OutcomeCanceled Outcome = "canceled"
)

// Classify maps a partner call result to an Outcome.
//
// Design decision: a nil error is success even if the parent context is already
// done. A typed-nil error is treated as error, not success. Recorded decision:
// if the call returned an error and the parent context is canceled or its
// deadline has passed, the outcome is canceled and is not a breaker failure.
// Otherwise a net.Error with Timeout()==true is timeout, and every other error,
// including HTTP 5xx, is error.
func Classify(ctx context.Context, err error) Outcome {
	if err == nil {
		return OutcomeSuccess
	}
	if ctx != nil && ctx.Err() != nil {
		return OutcomeCanceled
	}
	if isTypedNil(err) {
		return OutcomeError
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return OutcomeTimeout
	}
	return OutcomeError
}

func isTypedNil(err error) bool {
	value := reflect.ValueOf(err)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}
