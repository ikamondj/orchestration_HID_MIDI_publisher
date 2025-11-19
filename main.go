package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/karalabe/hid"
	"gitlab.com/gomidi/midi/v2"
	"gitlab.com/gomidi/midi/v2/driver/portmididrv"
)

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt, syscall.SIGTERM)
		<-c
		cancel()
	}()

	m := mqtt.NewClient(
		mqtt.NewClientOptions().
			AddBroker("tcp://localhost:1883").
			SetClientID("go-inputs"),
	)
	if t := m.Connect(); t.Wait() && t.Error() != nil {
		log.Fatal(t.Error())
	}

	go hidLoop(ctx, m)
	go midiLoop(ctx, m)

	<-ctx.Done()
}

func hidLoop(ctx context.Context, m mqtt.Client) {
	devs := hid.Enumerate(0, 0)
	for _, d := range devs {
		go func(info hid.DeviceInfo) {
			dev, err := info.Open()
			if err != nil {
				return
			}
			defer dev.Close()

			name := sanitize(info.Product)
			prev := make([]byte, 64)

			for ctx.Err() == nil {
				buf := make([]byte, 64)
				n, err := dev.Read(buf)
				if err != nil || n == 0 {
					continue
				}

				for i := 0; i < n; i++ {
					if buf[i] != prev[i] {
						val := buf[i]
						switch {
						case val == 0 && prev[i] != 0:
							m.Publish(fmt.Sprintf("inputs/hid/%s/button%d", name, i), 0, false, "released")
						case val != 0 && prev[i] == 0:
							m.Publish(fmt.Sprintf("inputs/hid/%s/button%d", name, i), 0, false, "pressed")
						default:
							m.Publish(fmt.Sprintf("inputs/hid/%s/axis%d", name, i), 0, false, fmt.Sprintf("%d", val))
						}
						prev[i] = val
					}
				}
			}
		}(d)
	}
}

func midiLoop(ctx context.Context, m mqtt.Client) {
	drv, err := portmididrv.New()
	if err != nil {
		return
	}
	defer drv.Close()

	ins, _ := drv.Ins()
	for _, in := range ins {
		go func(port midi.In) {
			if err := port.Open(); err != nil {
				return
			}
			defer port.Close()

			rd := port.Reader()
			pname := sanitize(port.String())

			for ctx.Err() == nil {
				msg, err := rd.Read()
				if err != nil {
					continue
				}

				switch {
				case msg.IsNoteOn():
					topic := fmt.Sprintf("inputs/midi/%s/note/%d", pname, msg.Data1())
					m.Publish(topic, 0, false, fmt.Sprintf("%d", msg.Data2()))
				case msg.IsNoteOff():
					topic := fmt.Sprintf("inputs/midi/%s/note/%d", pname, msg.Data1())
					m.Publish(topic, 0, false, "released")
				case msg.IsControlChange():
					cc := msg.Data1()
					val := msg.Data2()

					if val == 1 || val == 127 {
						m.Publish(fmt.Sprintf("inputs/midi/%s/incdec/%d", pname, cc), 0, false, fmt.Sprintf("%d", val))
					} else {
						m.Publish(fmt.Sprintf("inputs/midi/%s/cc/%d", pname, cc), 0, false, fmt.Sprintf("%d", val))
					}
				}
			}
		}(in)
	}
}

func sanitize(s string) string {
	out := ""
	for _, c := range s {
		switch {
		case c >= 'A' && c <= 'Z',
			c >= 'a' && c <= 'z',
			c >= '0' && c <= '9',
			c == '_' || c == '-':
			out += string(c)
		}
	}
	if out == "" {
		out = "dev"
	}
	return out
}
