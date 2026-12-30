// C ABI for the native mobile modules. Inputs and outputs are bounded, UTF-8 JSON. No logging.
package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"encoding/base64"
	"encoding/json"
	"github.com/google/uuid"
	"slices"
	"sync"
	"unsafe"

	"tapit/protocol"
	"tapit/protocol/session"
)

type command struct {
	PreferLAN  bool            `json:"prefer_lan"`
	Networks   []string        `json:"networks"`
	Agent      string          `json:"agent"`
	Op         string          `json:"op"`
	Name       string          `json:"name"`
	Invitation string          `json:"invite"`
	Record     string          `json:"record"`
	Handle     string          `json:"handle"`
	Kind       string          `json:"type"`
	Body       json.RawMessage `json:"body"`
	SessionID  string          `json:"session_id"`
	Ref        string          `json:"ref"`
	Dest       string          `json:"dest"`
	Offset     int64           `json:"offset"`
	Version    string          `json:"version"`
	Limit      int64           `json:"limit"`
	MaxBytes   int64           `json:"max_bytes"`
}
type object = map[string]any

var links sync.Map

func drop(id string) {
	if v, ok := links.LoadAndDelete(id); ok {
		v.(*link).close()
	}
}
func dispatch(c command) (object, error) {
	switch c.Op {
	case "inspect":
		inv, e := parseInvitation(c.Invitation)
		if e != nil {
			return nil, e
		}
		return object{"pin": inv.pin, "relay": inv.relay}, nil
	case "pair":
		bound, err := pair(c.Invitation, c.Name)
		if err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(bound)
		return object{"device": bound.Device, "pin": bound.Pin, "relay": bound.Relay, "record": base64.StdEncoding.EncodeToString(raw)}, nil
	case "open":
		raw, err := base64.StdEncoding.DecodeString(c.Record)
		var b binding
		if err != nil || json.Unmarshal(raw, &b) != nil {
			return nil, errAuth
		}
		previous := b.LAN
		l, snap, err := b.connectWith(c.PreferLAN, localNetworks(c.Networks))
		if err != nil {
			return nil, err
		}
		h := uuid.NewString()
		links.Store(h, l)
		result := object{"handle": h, "snapshot": snap, "transport": "relay"}
		if l.direct {
			result["transport"] = "lan"
		}
		if !slices.Equal(previous, b.LAN) {
			// Consumed inside the native vault adapter, never exposed to JS.
			updated, _ := json.Marshal(b)
			result["record"] = base64.StdEncoding.EncodeToString(updated)
		}
		return result, nil
	case "close":
		drop(c.Handle)
		return object{}, nil
	case "request":
		v, ok := links.Load(c.Handle)
		if !ok {
			return nil, errLink
		}
		wire := object{"v": protocol.Version, "id": uuid.NewString(), "type": c.Kind, "body": c.Body}
		if c.Agent != "" {
			wire["agent"] = c.Agent
		}
		data, err := json.Marshal(wire)
		if err != nil {
			return nil, errFrame
		}
		f, err := protocol.Decode(data)
		if err != nil {
			return nil, errFrame
		}
		r, err := v.(*link).exchange(f)
		if err == errNotNegotiated {
			denied := session.Result{Code: "not_available"}
			return object{"type": denied.Kind(), "body": denied}, nil
		}
		if err != nil {
			drop(c.Handle)
			return nil, err
		}
		return object{"type": r.Body.Kind(), "body": r.Body}, nil
	case "download":
		v, ok := links.Load(c.Handle)
		if !ok {
			return nil, errLink
		}
		res, err := v.(*link).downloadBatch(downloadRequest{
			Agent:     c.Agent,
			SessionID: c.SessionID,
			Ref:       c.Ref,
			Name:      c.Name,
			Dest:      c.Dest,
			Offset:    c.Offset,
			Version:   c.Version,
			Limit:     c.Limit,
			MaxBytes:  c.MaxBytes,
		})
		if err == errNotNegotiated || err == errFileUnavailable || err == errStorage {
			return object{"file_error": err.Error()}, nil
		}
		if err != nil {
			drop(c.Handle)
			return nil, err
		}
		return object{"version": res.Version, "name": res.Name, "size": res.Size, "offset": res.Offset, "done": res.Done}, nil
	default:
		return nil, errFrame
	}
}

//export tapit_call
func tapit_call(s *C.char) *C.char {
	var c command
	result := object{"error": "invalid_frame"}
	if s != nil && json.Unmarshal([]byte(C.GoString(s)), &c) == nil {
		out, err := dispatch(c)
		if err == nil {
			result = out
		} else {
			result = object{"error": err.Error()}
		}
	}
	output, _ := json.Marshal(result)
	return C.CString(string(output))
}

//export tapit_free
func tapit_free(p *C.char) { C.free(unsafe.Pointer(p)) }

func main() {}
