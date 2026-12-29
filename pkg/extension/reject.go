package extension

import "fmt"

// PublishRejected describes a plugin-level publish rejection with an MQTT reason code.
type PublishRejected struct {
	ReasonCode   byte
	ReasonString string
}

func (e *PublishRejected) Error() string {
	if e == nil {
		return "publish rejected"
	}
	if e.ReasonString != "" {
		return e.ReasonString
	}
	return fmt.Sprintf("publish rejected with reason 0x%02x", e.ReasonCode)
}

// RejectPublish constructs a publish rejection error for plugin hooks.
func RejectPublish(reasonCode byte, reason string) error {
	return &PublishRejected{ReasonCode: reasonCode, ReasonString: reason}
}
