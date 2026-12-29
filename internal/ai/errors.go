package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"charm.land/fantasy"
)

// ErrorKind categorizes AI configuration, provider, network, and cancellation failures.
type ErrorKind string

const (
	// ErrorKindNotConfigured indicates no provider or API key is configured.
	ErrorKindNotConfigured ErrorKind = "not_configured"
	// ErrorKindInvalidConfig indicates invalid provider, URL, or API key template config.
	ErrorKindInvalidConfig ErrorKind = "invalid_config"
	// ErrorKindAuth indicates an authentication or authorization rejection from the provider.
	ErrorKindAuth ErrorKind = "auth"
	// ErrorKindRateLimit indicates provider rate limiting / quota exhaustion.
	ErrorKindRateLimit ErrorKind = "rate_limit"
	// ErrorKindNetwork indicates a transport, DNS, TLS, timeout, or connection failure.
	ErrorKindNetwork ErrorKind = "network"
	// ErrorKindCanceled indicates the request was canceled via context.
	ErrorKindCanceled ErrorKind = "canceled"
	// ErrorKindProvider indicates an upstream provider error or malformed response.
	ErrorKindProvider ErrorKind = "provider"
)

// Error is a structured error returned by package ai.
type Error struct {
	Kind       ErrorKind
	Provider   ProviderID
	Model      string
	StatusCode int
	Retryable  bool
	Message    string
	Cause      error
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	var prefix string
	switch {
	case e.Provider != "" && e.Model != "":
		prefix = fmt.Sprintf("ai (%s/%s)", e.Provider, e.Model)
	case e.Provider != "":
		prefix = fmt.Sprintf("ai (%s)", e.Provider)
	default:
		prefix = "ai"
	}
	msg := e.Message
	if msg == "" && e.Cause != nil {
		msg = e.Cause.Error()
	}
	if msg == "" {
		msg = string(e.Kind)
	}
	if e.StatusCode > 0 {
		return fmt.Sprintf("%s [%s %d]: %s", prefix, e.Kind, e.StatusCode, msg)
	}
	return fmt.Sprintf("%s [%s]: %s", prefix, e.Kind, msg)
}

// Unwrap exposes the underlying error for errors.Is and errors.As.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// IsCanceled reports whether err represents a context cancellation.
func IsCanceled(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	var aiErr *Error
	if errors.As(err, &aiErr) {
		return aiErr.Kind == ErrorKindCanceled
	}
	return false
}

// IsNotConfigured reports whether err indicates missing AI configuration.
func IsNotConfigured(err error) bool {
	var aiErr *Error
	return errors.As(err, &aiErr) && aiErr.Kind == ErrorKindNotConfigured
}

// ClassifyError normalizes an arbitrary provider, transport, or context error
// into a structured *Error with sanitized message text.
func ClassifyError(err error, provider ProviderID, model string) *Error {
	if err == nil {
		return nil
	}

	var existing *Error
	if errors.As(err, &existing) {
		cp := *existing
		if cp.Provider == "" {
			cp.Provider = provider
		}
		if cp.Model == "" {
			cp.Model = model
		}
		cp.Message = sanitizeErrorMessage(cp.Message)
		return &cp
	}

	if errors.Is(err, context.Canceled) {
		return &Error{
			Kind:     ErrorKindCanceled,
			Provider: provider,
			Model:    model,
			Message:  "request canceled",
			Cause:    err,
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &Error{
			Kind:      ErrorKindNetwork,
			Provider:  provider,
			Model:     model,
			Retryable: true,
			Message:   "request timed out",
			Cause:     err,
		}
	}

	// Unwrap RetryError to inspect the terminal underlying error.
	var retryErr *fantasy.RetryError
	if errors.As(err, &retryErr) && retryErr.Unwrap() != nil {
		return ClassifyError(retryErr.Unwrap(), provider, model)
	}

	var pe *fantasy.ProviderError
	if errors.As(err, &pe) {
		kind := ErrorKindProvider
		switch {
		case pe.AuthError || pe.StatusCode == http.StatusUnauthorized || pe.StatusCode == http.StatusForbidden:
			kind = ErrorKindAuth
		case pe.StatusCode == http.StatusTooManyRequests || isRateLimitErrorType(pe.ErrorType):
			kind = ErrorKindRateLimit
		case fantasy.IsTransportError(pe.Cause) || isNetworkError(pe.Cause):
			kind = ErrorKindNetwork
		}
		msg := strings.TrimSpace(pe.Message)
		if msg == "" {
			msg = pe.Error()
		}
		return &Error{
			Kind:       kind,
			Provider:   provider,
			Model:      model,
			StatusCode: pe.StatusCode,
			Retryable:  pe.IsRetryable(),
			Message:    sanitizeErrorMessage(msg),
			Cause:      err,
		}
	}

	if fantasy.IsTransportError(err) || isNetworkError(err) {
		return &Error{
			Kind:      ErrorKindNetwork,
			Provider:  provider,
			Model:     model,
			Retryable: true,
			Message:   sanitizeErrorMessage(err.Error()),
			Cause:     err,
		}
	}

	return &Error{
		Kind:     ErrorKindProvider,
		Provider: provider,
		Model:    model,
		Message:  sanitizeErrorMessage(err.Error()),
		Cause:    err,
	}
}

func isRateLimitErrorType(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "rate_limit_error", "rate_limit_exceeded", "resource_exhausted", "too_many_requests":
		return true
	default:
		return false
	}
}

func isNetworkError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var urlErr *url.Error
	return errors.As(err, &urlErr)
}

func sanitizeErrorMessage(msg string) string {
	msg = stripControl(msg)
	msg = Redact(msg)
	return strings.TrimSpace(msg)
}
