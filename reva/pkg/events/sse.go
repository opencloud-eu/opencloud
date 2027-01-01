package events

import (
	"encoding/json"
)

// SendSSE instructs the sse service to send one or multiple notifications
type SendSSE struct {
	UserIDs []string
	Type    string
	Message []byte
}

// Unmarshal to fulfill umarshaller interface
func (SendSSE) Unmarshal(v []byte) (interface{}, error) {
	e := SendSSE{}
	err := json.Unmarshal(v, &e)
	return e, err
}

// BroadcastSSE instructs the sse service to send a notification to every user
// that currently has an open sse connection
type BroadcastSSE struct {
	Type    string
	Message []byte
}

// Unmarshal to fulfill umarshaller interface
func (BroadcastSSE) Unmarshal(v []byte) (interface{}, error) {
	e := BroadcastSSE{}
	err := json.Unmarshal(v, &e)
	return e, err
}
