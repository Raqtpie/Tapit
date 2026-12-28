//go:build tapit_p2p

package p2p

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

const label = "tapit.tls.v1"

var ErrDisabled = errors.New("peer transport disabled")

// Signals must be scoped to one negotiation on a mutually authenticated
// Tapit channel. Do not publish local candidate addresses to other peers.
type Signals interface {
	Send(context.Context, webrtc.SessionDescription) error
	Receive(context.Context) (webrtc.SessionDescription, error)
}

type Options struct {
	Enabled   bool
	Initiator bool
	Signals   Signals
	// Check the specific device's live authorization and local policy.
	Authorize func(context.Context) error
}

// Connect performs a single, bounded offer/answer exchange. The caller must
// cancel ctx on revocation. No automatic fallback or implicit retry is made.
func Connect(ctx context.Context, o Options) (net.Conn, error) {
	if !o.Enabled || o.Signals == nil || o.Authorize == nil {
		return nil, ErrDisabled
	}
	limit, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := limit.Err(); err != nil {
		return nil, err
	}
	if err := o.Authorize(limit); err != nil {
		return nil, err
	}
	var se webrtc.SettingEngine
	se.DetachDataChannels()
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetSCTPMaxMessageSize(chunk)
	api := webrtc.NewAPI(webrtc.WithSettingEngine(se))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, err
	}
	acquired := false
	defer func() {
		if !acquired {
			_ = pc.Close()
		}
	}()
	ready := make(chan *stream, 1)
	failed := make(chan struct{}, 1)
	fail := func() {
		select {
		case failed <- struct{}{}:
		default:
		}
	}
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed {
			fail()
		}
	})
	var claimed atomic.Bool
	bind := func(dc *webrtc.DataChannel) {
		if dc.Label() != label || !dc.Ordered() || dc.MaxPacketLifeTime() != nil || dc.MaxRetransmits() != nil || !claimed.CompareAndSwap(false, true) {
			_ = dc.Close()
			return
		}
		dc.OnOpen(func() {
			ch, err := dc.DetachWithDeadline()
			if err != nil {
				fail()
				return
			}
			ready <- &stream{ch: ch, pc: pc}
		})
	}
	if o.Initiator {
		pc.OnDataChannel(func(dc *webrtc.DataChannel) { _ = dc.Close() })
		dc, err := pc.CreateDataChannel(label, nil)
		if err != nil {
			return nil, err
		}
		bind(dc)
	} else {
		pc.OnDataChannel(bind)
	}

	receive := func(expected webrtc.SDPType) error {
		sd, err := o.Signals.Receive(limit)
		if err != nil {
			return err
		}
		if sd.Type != expected || len(sd.SDP) == 0 || len(sd.SDP) > 64<<10 {
			return errors.New("invalid peer description")
		}
		if err = o.Authorize(limit); err != nil {
			return err
		}
		return pc.SetRemoteDescription(sd)
	}
	var local webrtc.SessionDescription
	if o.Initiator {
		local, err = pc.CreateOffer(nil)
	} else {
		if err = receive(webrtc.SDPTypeOffer); err != nil {
			return nil, err
		}
		local, err = pc.CreateAnswer(nil)
	}
	if err != nil {
		return nil, err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(local); err != nil {
		return nil, err
	}
	select {
	case <-limit.Done():
		return nil, limit.Err()
	case <-failed:
		return nil, net.ErrClosed
	case <-gathered:
	}
	if err = o.Authorize(limit); err != nil {
		return nil, err
	}
	sd := pc.LocalDescription()
	if sd == nil || len(sd.SDP) > 64<<10 {
		return nil, errors.New("missing or oversized local description")
	}
	if err = o.Signals.Send(limit, *sd); err != nil {
		return nil, err
	}
	if o.Initiator {
		if err = receive(webrtc.SDPTypeAnswer); err != nil {
			return nil, err
		}
	}
	select {
	case <-limit.Done():
		return nil, limit.Err()
	case <-failed:
		return nil, net.ErrClosed
	case s := <-ready:
		if err = o.Authorize(limit); err != nil {
			return nil, err
		}
		s.stop = context.AfterFunc(ctx, func() { _ = pc.Close() })
		acquired = true
		return s, nil
	}
}
