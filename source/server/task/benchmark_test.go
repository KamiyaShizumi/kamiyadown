package task

import (
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type zeroReader struct{}

func (zeroReader) Read(data []byte) (int, error) { clear(data); return len(data), nil }
func BenchmarkDownloadCopy(b *testing.B) {
	const size = 16 * 1024 * 1024
	for _, name := range []string{"Legacy1KiB", "Pooled128KiB"} {
		b.Run(name, func(b *testing.B) {
			file, err := os.Create(filepath.Join(b.TempDir(), "copy.bin"))
			if err != nil {
				b.Fatal(err)
			}
			defer file.Close()
			b.ReportAllocs()
			b.SetBytes(size)
			var mutex sync.Mutex
			b.ResetTimer()
			for n := 0; n < b.N; n++ {
				if _, err := file.Seek(0, io.SeekStart); err != nil {
					b.Fatal(err)
				}
				source := io.LimitReader(zeroReader{}, size)
				if name == "Legacy1KiB" {
					reader := io.TeeReader(source, file)
					buffer := make([]byte, 1024)
					var current int64
					for {
						count, err := reader.Read(buffer)
						if err != nil && err != io.EOF {
							b.Fatal(err)
						}
						if count == 0 {
							break
						}
						mutex.Lock()
						current += int64(count)
						_ = float64(current) / size
						mutex.Unlock()
					}
				} else {
					last := time.Now()
					_, err := copyStream(file, source, func(current int64) {
						now := time.Now()
						if now.Sub(last) >= progressInterval {
							mutex.Lock()
							_ = float64(current) / size
							mutex.Unlock()
							last = now
						}
					})
					if err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
