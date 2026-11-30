package llm

// ModelFor supplies the model name for events and callers that wrap a Client.
func (c *openaiClient) ModelFor(kind Kind) string {
	if kind == Planning || kind == Coding {
		return c.cfg.Models.Strong
	}
	return c.cfg.Models.Fast
}

func (f *fakeClient) ModelFor(kind Kind) string {
	if kind == Planning || kind == Coding {
		return "fake-strong"
	}
	return "fake-fast"
}

func ModelFor(client Client, kind Kind) string {
	if source, ok := client.(interface{ ModelFor(Kind) string }); ok {
		return source.ModelFor(kind)
	}
	// An empty override lets an injected client choose its own model.
	return ""
}
