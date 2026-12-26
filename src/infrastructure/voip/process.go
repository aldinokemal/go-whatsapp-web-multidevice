// Package voip verifies and manages the optional direct voice executable.
package voip

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip/wire"
)

var errProtocol = errors.New("incompatible voice worker")
var errProcess = errors.New("voice worker stopped")
var ErrVideoDropped = errors.New("worker video queue full")

// Each process gets one call. An independent bounded queue prevents a stalled
// worker from blocking the whatsmeow event loop or another device.
type Process struct {
	path     string // verified source, set before the process is shared
	video    bool   // immutable after the verified hello
	events   chan wire.Message
	commands chan wire.Message
	stop     chan struct{}
	done     chan struct{}
	once     sync.Once
}

func (p *Process) SupportsVideo() bool { return p.video }

func (p *Process) Events() <-chan wire.Message { return p.events }

func (p *Process) Close() { p.once.Do(func() { close(p.stop) }) }

func (p *Process) Send(m wire.Message) error {
	select {
	case <-p.stop:
		return errProcess
	default:
	}
	// Keep control and audio slots available even if the camera outruns IPC.
	if m.Op == "video" {
		if !p.video || !wire.ValidVideo(m.Frame, m.Orientation) {
			return errProtocol
		}
		if len(p.commands) >= 2 {
			return ErrVideoDropped
		}
	}
	select {
	case <-p.stop:
		return errProcess
	case p.commands <- m:
		return nil
	default:
		if m.Op == "video" || m.Op == "keyframe" {
			return ErrVideoDropped
		}
		p.Close()
		return errProcess
	}
}

// receive forwards worker messages until the pipe closes or the queue fills.
func (p *Process) receive(output io.Reader) {
	for {
		m, err := wire.Read(output)
		if err != nil {
			return
		}
		if m.Op == "video" && len(p.events) >= 2 {
			// Later deltas depend on the dropped picture. Ask the peer for an IDR.
			if len(p.commands) < 2 {
				select {
				case p.commands <- wire.Message{Op: "keyframe", ID: m.ID}:
				default:
				}
			}
			continue
		}
		select {
		case p.events <- m:
			continue
		case <-p.stop:
		default:
		}
		return
	}
}

func launch(ctx context.Context, path, version string) (*Process, error) {
	if !filepath.IsAbs(path) {
		return nil, errProcess
	}
	cmd := exec.Command(path)
	cmd.Dir = filepath.Dir(path)
	cmd.Env = []string{}
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		input.Close()
		output.Close()
		return nil, err
	}
	p := &Process{events: make(chan wire.Message, 16), commands: make(chan wire.Message, 16), stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer p.Close()
		for {
			select {
			case <-p.stop:
				return
			case m := <-p.commands:
				if wire.Write(input, m) != nil {
					return
				}
			}
		}
	}()
	go func() {
		<-p.stop
		// EOF allows cooperative shutdown, including relay cleanup.
		timer := time.AfterFunc(time.Second, func() { _ = cmd.Process.Kill() })
		_ = input.Close()
		<-p.done
		timer.Stop()
	}()
	go func() {
		defer close(p.done)
		defer close(p.events)
		p.receive(output)
		p.Close()
		_ = cmd.Wait()
	}()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_ = p.Send(wire.Message{Op: "ping"})
	for _, op := range []string{"hello", "pong"} {
		select {
		case m, ok := <-p.events:
			if !ok {
				p.Close()
				return nil, errProcess
			}
			if m.Op != op || (op == "hello" && (m.Protocol != wire.Protocol || m.Version != version)) {
				p.Close()
				return nil, errProtocol
			}
			if op == "hello" {
				p.video = m.Video
			}
		case <-ctx.Done():
			p.Close()
			return nil, ctx.Err()
		}
	}
	return p, nil
}
