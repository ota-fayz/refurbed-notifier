package input

// AssemblyCap is the capacity of the line-assembly buffer (spec §5.2, SD13).
func (lr *LineReader) AssemblyCap() int { return cap(lr.acc) }
