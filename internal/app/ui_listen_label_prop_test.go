package app

import (
	"fmt"
	"testing"

	"pgregory.net/rapid"

	"github.com/lianxin255/jumpboard/internal/model"
)

// propMapping 抽一条规则，覆盖监听标签要分辨的每种组合：四种协议、端口留空或显式、
// 有域名或用回环地址。
func propMapping(t *rapid.T) model.Mapping {
	t.Helper()
	m := model.Mapping{
		Name:         "规则",
		Protocol:     rapid.SampledFrom([]model.Protocol{model.TCP, model.UDP, model.HTTP, model.HTTPS}).Draw(t, "protocol"),
		UpstreamHost: "10.0.0.9",
		UpstreamPort: 8080,
		ServerNames:  rapid.SampledFrom([]string{"", "a.example.com"}).Draw(t, "serverNames"),
	}
	if !rapid.Bool().Draw(t, "blankPort") {
		m.ListenPort = rapid.IntRange(1, 65535).Draw(t, "listenPort")
	}
	return m
}

// TestPropListenLabelSaysThePortOrThatThereIsNone：规则下的标签从不编造地址。
// 没有端口的 TCP/UDP 规则照实说、不带标记；留空的 Web 规则显示默认端口并带标记；
// 显式端口显示该端口、不带标记。
func TestPropListenLabelSaysThePortOrThatThereIsNone(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := propMapping(t)
		label, defaultPort := localListenLabel(m)
		host := "127.0.0.1"
		if m.ServerNames != "" {
			host = m.ServerNames
		}
		switch {
		case m.ListenPort != 0:
			want := fmt.Sprintf("%s:%d", host, m.ListenPort)
			if label != want || defaultPort {
				t.Fatalf("port %d labels as %q (默认标记 %t), want %q without the marker", m.ListenPort, label, defaultPort, want)
			}
		case m.Protocol.IsStream():
			if label != "未设置端口" || defaultPort {
				t.Fatalf("a blank %s port labels as %q (默认标记 %t), want 未设置端口 without the marker", m.Protocol, label, defaultPort)
			}
		default:
			port := 80
			if m.Protocol == model.HTTPS {
				port = 443
			}
			want := fmt.Sprintf("%s:%d", host, port)
			if label != want || !defaultPort {
				t.Fatalf("a blank %s port labels as %q (默认标记 %t), want %q with the marker", m.Protocol, label, defaultPort, want)
			}
		}
	})
}

func TestPropCopyAddressPreservesClipboardOnMissingStreamPort(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := propMapping(t)
		port := m.ListenPort
		if port == 0 {
			switch m.Protocol {
			case model.HTTPS:
				port = 443
			case model.HTTP:
				port = 80
			default:
				port = rapid.IntRange(1, 65535).Draw(t, "previousPort")
				m.ListenPort = port
			}
		}
		host := m.ServerNames
		if host == "" {
			host = "本机"
		}
		want := fmt.Sprintf("%s:%d", host, port)
		var writes []string
		a := &App{Clipboard: func(value string) { writes = append(writes, value) }}
		if err := a.CopyAddress(m); err != nil {
			t.Fatal(err)
		}
		m.Protocol = rapid.SampledFrom([]model.Protocol{model.TCP, model.UDP}).Draw(t, "missingPortProtocol")
		m.ListenPort = 0
		if err := a.CopyAddress(m); err == nil {
			t.Fatalf("copied an address for %s without a port: %q", m.Protocol, writes)
		}
		if len(writes) != 1 || writes[0] != want || a.Copied() != want {
			t.Fatalf("clipboard writes=%q, last copy=%q, want only %q", writes, a.Copied(), want)
		}
	})
}
