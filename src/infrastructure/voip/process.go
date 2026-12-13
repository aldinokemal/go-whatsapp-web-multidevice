// Package voip verifies and manages the optional direct voice executable.
package voip

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/voip/wire"
)

var errProtocol = errors.New("incompatible voice worker")
var errProcess = errors.New("voice worker stopped")

// Each process gets one call. An independent bounded queue prevents a stalled
// worker from blocking the whatsmeow event loop or another device.
type Process struct {
	events   chan wire.Message
	commands chan wire.Message
	stop     chan struct{}
	done     chan struct{}
	once     sync.Once
}

func (p *Process) Events() <-chan wire.Message { return p.events }

func (p *Process) Close() { p.once.Do(func() { close(p.stop) }) }

func (p *Process) Send(m wire.Message) error {
	select {
	case <-p.stop:
		return errProcess
	default:
	}
	select {
	case <-p.stop:
		return errProcess
	case p.commands <- m:
		return nil
	default:
		p.Close()
		return errProcess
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
		for {
			m, err := wire.Read(output)
			if err != nil {
				break
			}
			select {
			case p.events <- m:
				continue
			case <-p.stop:
			default:
			}
			break
		}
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
		case <-ctx.Done():
			p.Close()
			return nil, ctx.Err()
		}
	}
	return p, nil
}
