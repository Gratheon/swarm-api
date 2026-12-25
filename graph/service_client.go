package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// serviceCaller calls internal endpoints of other services.
type serviceCaller interface {
	Call(ctx context.Context, service string, action string, payload interface{}) error
}

const (
	serviceUserCycle     = "user-cycle"
	serviceImageSplitter = "image-splitter"
)

// serviceError is a refusal explained by the called service, unlike network failures.
type serviceError struct {
	Code string
}

func (e *serviceError) Error() string { return "service refused the call: " + e.Code }

// signedServiceClient proves the caller with a short-lived JWT signed by the key all services share.
// WHY: the services listen on public interfaces, so the network location alone proves nothing.
// The token has no user_id claim, so it can never be used as a user session.
type signedServiceClient struct {
	key  []byte
	urls map[string]string
}

func (c *signedServiceClient) Call(ctx context.Context, service string, action string, payload interface{}) error {
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss":     "swarm-api",
		"aud":     service + "/" + action,
		"exp":     time.Now().Add(time.Minute).Unix(),
		"payload": payload,
	}).SignedString(c.key)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]string{"token": token})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	url := strings.TrimRight(c.urls[service], "/") + "/internal/" + action
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")

	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusOK {
		return nil
	}

	var refusal struct {
		Code string `json:"code"`
	}
	content, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
	if json.Unmarshal(content, &refusal) == nil && refusal.Code != "" {
		return &serviceError{Code: refusal.Code}
	}
	return fmt.Errorf("%s/%s returned HTTP %d", service, action, response.StatusCode)
}
