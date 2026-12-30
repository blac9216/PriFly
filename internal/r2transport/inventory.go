package r2transport

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"strconv"
)

// ErrNoInventory says that the storage did not list everything, so its size is not known.
var ErrNoInventory = errors.New("the storage's inventory is not complete")

// Stored lists every object under prefix as this client, and returns the sum of their sizes. It sends each page's
// request once: after a failure the caller starts again. A storage that never comes to an end uses up the client's room.
func (t *Transport) Stored(ctx context.Context, client, prefix string) (sum int64, err error) {
	q := url.Values{"list-type": {"2"}, "prefix": {prefix}}
	for {
		resp, err := t.Send(ctx, client, Request{Method: "GET", Query: q})
		if err != nil {
			return 0, fmt.Errorf("%w: %w", ErrNoInventory, err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		var page struct {
			XMLName  xml.Name `xml:"ListBucketResult"`
			More     string   `xml:"IsTruncated"` // as text, because an empty one would be read as false
			Next     string   `xml:"NextContinuationToken"`
			Contents []struct {
				Size string // and this one as 0
			}
		}
		if err == nil && resp.StatusCode == 200 {
			err = xml.Unmarshal(b, &page)
		}
		if err != nil || page.More != "true" && page.More != "false" || page.More == "true" && (page.Next == "" || page.Next == q.Get("continuation-token")) {
			return 0, errors.Join(fmt.Errorf("%w: status %d", ErrNoInventory, resp.StatusCode), err)
		}
		for _, o := range page.Contents {
			n, err := strconv.ParseInt(o.Size, 10, 64)
			if err != nil || n < 0 || n > math.MaxInt64-sum {
				return 0, fmt.Errorf("%w: an object without a possible size: %q", ErrNoInventory, o.Size)
			}
			sum += n
		}
		if page.More == "false" {
			return sum, nil
		}
		q.Set("continuation-token", page.Next)
	}
}
