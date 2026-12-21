package lan

import (
	"context"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
)

type fixedChunkReader struct {
	remaining int64
	chunk     int
	fill      []byte
}

func (r *fixedChunkReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	n := r.chunk
	if n > len(p) {
		n = len(p)
	}
	if int64(n) > r.remaining {
		n = int(r.remaining)
	}
	copy(p[:n], r.fill[:n])
	r.remaining -= int64(n)
	return n, nil
}

type countingDiscardWriter struct {
	writes atomic.Int64
	hdr    http.Header
}

func (w *countingDiscardWriter) Header() http.Header         { return w.hdr }
func (w *countingDiscardWriter) WriteHeader(int)             {}
func (w *countingDiscardWriter) Flush()                      {}
func (w *countingDiscardWriter) Write(p []byte) (int, error) { w.writes.Add(1); return len(p), nil }

func runHotPathBench(b *testing.B, totalBytes int64, readSize int, tier DirectBufferTier) {
	b.Helper()
	fill := make([]byte, readSize)
	for i := range fill {
		fill[i] = byte(i)
	}
	mib := float64(totalBytes) / (1 << 20)
	var sumWrites int64
	var sumTTFBUS float64

	b.SetBytes(totalBytes)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		src := &fixedChunkReader{remaining: totalBytes, chunk: readSize, fill: fill}
		dst := &countingDiscardWriter{hdr: http.Header{}}
		st := StreamViaDirectBuffer(context.Background(), dst, src, nil, tier, nil, nil)
		if st.CopyErr != nil || st.Written != totalBytes {
			b.Fatalf("written=%d err=%v", st.Written, st.CopyErr)
		}
		sumWrites += dst.writes.Load()
		sumTTFBUS += float64(st.TTFB.Microseconds())
	}
	b.StopTimer()
	if b.N > 0 {
		b.ReportMetric(float64(sumWrites)/float64(b.N)/mib, "writes/MiB")
		b.ReportMetric(sumTTFBUS/float64(b.N), "ttfb_us")
	}
}

func BenchmarkDirectBufferHotPath16MiB_32KiBReads(b *testing.B) {
	runHotPathBench(b, 16<<20, 32*1024, DirectBufferMedium)
}

func BenchmarkDirectBufferHotPath16MiB_4KiBPipeReads(b *testing.B) {
	runHotPathBench(b, 16<<20, 4*1024, DirectBufferMedium)
}

func BenchmarkDirectBufferHotPathConcurrent3x8MiB(b *testing.B) {
	const streams = 3
	const perStream = 8 << 20
	const readSize = 32 * 1024
	fill := make([]byte, readSize)
	mib := float64(streams*perStream) / (1 << 20)
	var sumWrites int64

	b.SetBytes(streams * perStream)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var wg sync.WaitGroup
		var iterWrites atomic.Int64
		for s := 0; s < streams; s++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				src := &fixedChunkReader{remaining: perStream, chunk: readSize, fill: fill}
				dst := &countingDiscardWriter{hdr: http.Header{}}
				st := StreamViaDirectBuffer(context.Background(), dst, src, nil, DirectBufferMedium, nil, nil)
				if st.CopyErr != nil || st.Written != perStream {
					b.Errorf("written=%d err=%v", st.Written, st.CopyErr)
				}
				iterWrites.Add(dst.writes.Load())
			}()
		}
		wg.Wait()
		sumWrites += iterWrites.Load()
	}
	b.StopTimer()
	if b.N > 0 {
		b.ReportMetric(float64(sumWrites)/float64(b.N)/mib, "writes/MiB")
	}
}
