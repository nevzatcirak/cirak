package docker

// test-only views of the reader's buffers
func (r *ConnectReader) buffered() int { return len(r.line) }
func (r *ConnectReader) raw() []byte   { return r.line[:cap(r.line)] }
