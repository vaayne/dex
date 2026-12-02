package outbound

import "sync/atomic"

// byteQueue has one producer and one consumer. It bounds both small and large chunks.
type byteQueue struct {
	chunks chan []byte
	bytes  atomic.Int64
}

func newByteQueue() *byteQueue { return &byteQueue{chunks: make(chan []byte, maxOutputChunks)} }

func (q *byteQueue) push(data []byte) bool {
	size := int64(len(data))
	if q.bytes.Add(size) <= maxOutputBytes {
		select {
		case q.chunks <- data:
			return true
		default:
		}
	}
	q.bytes.Add(-size)
	return false
}

func (q *byteQueue) consume(data []byte) { q.bytes.Add(-int64(len(data))) }
