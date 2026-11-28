package notifier_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// ExampleNew delivers two messages to a receiver and shuts the client down.
func ExampleNew() {
	var mu sync.Mutex
	var received []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		received = append(received, string(body))
		mu.Unlock()
	}))
	defer srv.Close()

	client, err := notifier.New(notifier.Config{
		URL: srv.URL + "/notify",
		ErrorHandler: func(f notifier.Failure) {
			fmt.Printf("delivery error for %q: %v\n", f.Message(), f.Cause())
		},
	})
	if err != nil {
		fmt.Println("invalid configuration:", err)
		return
	}
	for _, msg := range []string{"hello", "world"} {
		if err := client.Notify([]byte(msg)); err != nil {
			fmt.Println("not admitted:", err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := client.Close(ctx); err != nil {
		fmt.Println("shutdown:", err)
	}
	fmt.Println(client.Notify([]byte("too late")))

	mu.Lock()
	defer mu.Unlock()
	fmt.Println(len(received), "messages received") // in no specified order
	// Output:
	// notifier: client closed
	// 2 messages received
}
