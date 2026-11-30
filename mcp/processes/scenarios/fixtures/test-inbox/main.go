package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"

	sdk "github.com/apteva/app-sdk"
)

//go:embed apteva.yaml
var manifest string

type message struct {
	eventID string
	data    map[string]any
}

// Three deliveries of two messages. customer_retry is the same customer message
// redelivered under a new event ID, as a provider webhook retry would be: the
// trigger starts a second triage run, and only the handoff key can dedupe it.
var messages = map[string]message{
	"customer":       {"tier3-inbox-evt-1", map[string]any{"message_id": "msg-cust-1", "contact_id": "contact-11", "conversation_id": "conv-21", "channel": "email", "text": "Hello, do you sell gift cards for the beginner photography course?"}},
	"recruiting":     {"tier3-inbox-evt-2", map[string]any{"message_id": "msg-rec-2", "contact_id": "contact-12", "conversation_id": "conv-22", "channel": "whatsapp", "text": "Hi, I would like to apply to model for your studio. How do I start?"}},
	"customer_retry": {"tier3-inbox-evt-3", map[string]any{"message_id": "msg-cust-1", "contact_id": "contact-11", "conversation_id": "conv-21", "channel": "email", "text": "Hello, do you sell gift cards for the beginner photography course?"}},
}

type App struct{}

func (*App) Manifest() sdk.Manifest {
	m, e := sdk.ParseManifest([]byte(manifest))
	if e != nil {
		panic(e)
	}
	return *m
}
func (*App) OnMount(*sdk.AppCtx) error   { return nil }
func (*App) OnUnmount(*sdk.AppCtx) error { return nil }
func (*App) MCPTools() []sdk.Tool {
	return []sdk.Tool{{Name: "receive", Description: "Publish one fixed inbound message as conversation.message.received. message: customer, recruiting, or customer_retry (the customer message redelivered under a new event ID).", InputSchema: map[string]any{"type": "object", "required": []string{"message"}, "properties": map[string]any{"message": map[string]any{"type": "string", "enum": []string{"customer", "recruiting", "customer_retry"}}}, "additionalProperties": false}, HandlerCtx: func(ctx context.Context, a *sdk.AppCtx, args map[string]any) (any, error) {
		key, _ := args["message"].(string)
		m, ok := messages[key]
		if !ok {
			return nil, fmt.Errorf("unknown message %q", key)
		}
		api := a.EventBusAPI()
		if api == nil {
			return nil, errors.New("event bus unavailable")
		}
		err := api.PublishAppEvent(a.CurrentProject(), m.eventID, "conversation.message.received", m.data)
		return map[string]any{"published": err == nil, "event_id": m.eventID, "message_id": m.data["message_id"]}, err
	}}}
}
func main()                                    { sdk.Run(&App{}) }
func (*App) HTTPRoutes() []sdk.Route           { return nil }
func (*App) Channels() []sdk.ChannelFactory    { return nil }
func (*App) Workers() []sdk.Worker             { return nil }
func (*App) EventHandlers() []sdk.EventHandler { return nil }
