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
	"strings"
)

// ErrNoInventory says that the storage did not list everything, so what it holds is not known.
var ErrNoInventory = errors.New("the storage's inventory is not complete")

// Stored is the sum of the sizes of every object under prefix, which List lists.
func (t *Transport) Stored(ctx context.Context, client, prefix string) (sum int64, err error) {
	err = t.List(ctx, client, prefix, func(_ string, size int64) error {
		if size > math.MaxInt64-sum {
			return fmt.Errorf("%w: more bytes than can be counted", ErrNoInventory)
		}
		sum += size
		return nil
	})
	if err != nil {
		return 0, err
	}
	return sum, nil
}

// List gives each the key and the size of every object under prefix, listed as this client, until one is refused. It
// sends each page's request once: after an error the objects so far may not be all, and the caller starts again. A
// storage that never comes to an end uses up the client's room.
func (t *Transport) List(ctx context.Context, client, prefix string, each func(key string, size int64) error) error {
	q := url.Values{"list-type": {"2"}, "prefix": {prefix}}
	for {
		resp, err := t.Send(ctx, client, Request{Method: "GET", Query: q})
		if err != nil {
			return fmt.Errorf("%w: %w", ErrNoInventory, err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		var page struct {
			XMLName  xml.Name `xml:"ListBucketResult"`
			More     string   `xml:"IsTruncated"` // as text, because an empty one would be read as false
			Next     string   `xml:"NextContinuationToken"`
			Contents []struct {
				Key  string
				Size string // and this one as 0
			}
		}
		if err == nil && resp.StatusCode == 200 {
			err = xml.Unmarshal(b, &page)
		}
		if err != nil || page.More != "true" && page.More != "false" || page.More == "true" && (page.Next == "" || page.Next == q.Get("continuation-token")) {
			return errors.Join(fmt.Errorf("%w: status %d", ErrNoInventory, resp.StatusCode), err)
		}
		for _, o := range page.Contents {
			n, err := strconv.ParseInt(o.Size, 10, 64)
			if err != nil || n < 0 || !strings.HasPrefix(o.Key, prefix) {
				return fmt.Errorf("%w: an object without a possible name or size: %q, %q", ErrNoInventory, o.Key, o.Size)
			} else if err := each(o.Key, n); err != nil {
				return err
			}
		}
		if page.More == "false" {
			return nil
		}
		q.Set("continuation-token", page.Next)
	}
}
