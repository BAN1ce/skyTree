package extension

// ClientLimits carries per-connection publish constraints resolved by an
// embedded application (for example via AuthProvider). Zero values mean the
// broker global defaults apply.
type ClientLimits struct {
	PublishRatePerSecond int
	MaxPublishBytes      int
}
