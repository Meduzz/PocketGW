// Package openai speaks the OpenAI-compatible wire protocol used by
// providers configured in pkg/config.
package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/Meduzz/PocketGW/pkg/config"
	"github.com/Meduzz/PocketGW/pkg/models"
	"github.com/Meduzz/PocketGW/pkg/upstream"
)

// Client is a stateless shell over an upstream router; feed it a provider.
type Client struct {
	up *upstream.Router
}

// ModelsResponse is the OpenAI GET /models payload.
type (
	ModelsResponse struct {
		Object string        `json:"object"`
		Data   []ModelObject `json:"data"`
	}

	ModelObject struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Created int64  `json:"created"`
		OwnedBy string `json:"owned_by"`
	}
)

func New(up *upstream.Router) *Client {
	if up == nil {
		up = upstream.New()
	}
	return &Client{up: up}
}

// ListModels returns the models of the given provider.
func (c *Client) ListModels(ctx context.Context, p *config.Provider) ([]*models.Model, error) {
	resp, err := c.up.Do(ctx, p, http.MethodGet, "/models", nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p.Slug, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512)) // small peek for context
		return nil, fmt.Errorf("%s: %s: %s", p.Slug, resp.Status, msg)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}

	var parsed ModelsResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("%s: parse models: %w", p.Slug, err)
	}

	list := make([]*models.Model, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		list = append(list, &models.Model{Provider: p.Slug, Name: m.ID, Created: m.Created})
	}
	return list, nil
}
