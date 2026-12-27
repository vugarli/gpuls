package scenario

import (
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/vugarli/gpuls/internal/sink"
)

var (
	// mqttKeys are the settings that an MQTT sink has.
	mqttKeys = []string{"qos", "connections", "username", "password"}
	// remoteKeys are those of all sinks that need a server.
	remoteKeys = append([]string{"qos", "username", "password"}, httpKeys...)
)

var placeholder = regexp.MustCompile(`\{[^{}]*\}`)

// mqtt reads the settings of an MQTT sink; from is nil if it only has an
// address. Messages do not repeat the address, which can hold a password.
func (l *loader) mqtt(address value, text string, from section) *sink.MQTTConfig {
	const example = "like mqtt://localhost:1883/fleet/{id}"
	scheme, rest, _ := strings.Cut(text, "://")
	// Not a real URL, as a topic can have any characters.
	server, topic, _ := strings.Cut(rest, "/")
	c := &sink.MQTTConfig{TLS: scheme == "mqtts", Topic: topic}

	u, err := url.Parse("mqtt://" + server)
	if err == nil && u.Port() != "" {
		_, err = strconv.ParseUint(u.Port(), 10, 16)
	}
	if err != nil || u.Hostname() == "" {
		l.add(address, "needs a server, %s", example)
	} else {
		port := u.Port()
		if port == "" {
			port = "1883"
			if c.TLS {
				port = "8883"
			}
		}
		c.Host = net.JoinHostPort(u.Hostname(), port)
		c.Username = u.User.Username()
		c.Password, _ = u.User.Password()
	}

	switch {
	case topic == "":
		l.add(address, "needs a topic, %s", example)
	case strings.ContainsAny(topic, "+#"):
		l.add(address, "has + or # in the topic, which is only for subscribing")
	}
	for _, p := range placeholder.FindAllString(topic, -1) {
		if p != "{id}" && p != "{group}" {
			l.add(address, "has %s in the topic, but only {id} and {group} can be filled in", p)
		}
	}

	c.QoS = byte(read(l, from, "qos", 1, intBetween(0, 1)).val)
	c.Connections = read(l, from, "connections", 1, intBetween(1, 1000)).val
	c.Username = read(l, from, "username", c.Username, parseText).val
	password := read(l, from, "password", c.Password, parseText)
	c.Password = password.val
	if password.set && c.Username == "" {
		l.add(password.value, "needs a username too")
	}
	c.Secrets = slices.Clone(l.secrets)
	return c
}

// setDevices is for sinks that need the names of the devices.
func (s *Sink) setDevices(groups []sink.DeviceGroup) {
	if s != nil && s.MQTT != nil {
		s.MQTT.Groups = groups
	}
}
