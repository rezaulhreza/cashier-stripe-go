package cashiertest

import (
	"fmt"
	"maps"
	"time"
)

// createWebhookEndpoint stores an enabled endpoint and returns it with its
// signing secret, which only this response holds.
func (f *FakeStripe) createWebhookEndpoint(p map[string]any) (any, error) {
	endpointURL := stringParam(p, "url")
	if endpointURL == "" {
		return nil, missingParam("url")
	}
	events := localeList(p["enabled_events"])
	if len(events) == 0 {
		return nil, missingParam("enabled_events")
	}
	f.webhookEndpointSeq++
	id := fmt.Sprintf("we_fake_%d", f.webhookEndpointSeq)
	endpoint := map[string]any{
		"id": id, "object": "webhook_endpoint", "created": time.Now().Unix(), "livemode": false,
		"url": endpointURL, "enabled_events": events, "status": "enabled", "metadata": map[string]any{},
	}
	for _, k := range []string{"api_version", "description"} {
		if v := stringParam(p, k); v != "" {
			endpoint[k] = v
		}
	}
	f.webhookEndpoints[id] = endpoint
	out := maps.Clone(endpoint)
	out["secret"] = fmt.Sprintf("whsec_fake_%d", f.webhookEndpointSeq)
	return out, nil
}

// updateWebhookEndpoint turns an endpoint on or off and changes its
// description.
func (f *FakeStripe) updateWebhookEndpoint(id string, p map[string]any) (any, error) {
	endpoint, ok := f.webhookEndpoints[id]
	if !ok {
		return nil, notFound("webhook_endpoint", id)
	}
	switch stringParam(p, "disabled") {
	case "true":
		endpoint["status"] = "disabled"
	case "false":
		endpoint["status"] = "enabled"
	}
	if v, ok := p["description"].(string); ok {
		endpoint["description"] = v
	}
	return endpoint, nil
}
