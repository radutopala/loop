package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// CookieInfo is a cookie as Chrome holds it.
type CookieInfo struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Expires  float64 `json:"expires"` // Unix seconds; -1 for a session cookie
	HTTPOnly bool    `json:"httpOnly"`
	Secure   bool    `json:"secure"`
	Session  bool    `json:"session"`
	SameSite string  `json:"sameSite,omitempty"`
	// PartitionKey is the site a partitioned cookie is kept under.
	PartitionKey json.RawMessage `json:"partitionKey,omitempty"`
}

// CookieFilter narrows Cookies; an empty field filters nothing.
type CookieFilter struct {
	URL    string // cookies a request to this URL would carry
	Domain string // this domain and its subdomains
	Name   string
}

// Cookies returns the browser's cookies, HttpOnly ones included. URL needs an
// open tab, targetID.
func (d *DevTools) Cookies(ctx context.Context, targetID string, f CookieFilter) ([]CookieInfo, error) {
	var res struct {
		Cookies []CookieInfo `json:"cookies"`
	}
	var err error
	if f.URL != "" {
		err = d.Send(ctx, targetID, "Network.getCookies", map[string]any{"urls": []string{f.URL}}, &res)
	} else {
		err = d.Send(ctx, "", "Storage.getCookies", nil, &res)
	}
	if err != nil {
		return nil, err
	}
	domain := strings.ToLower(strings.TrimPrefix(f.Domain, "."))
	var out []CookieInfo
	for _, c := range res.Cookies {
		host := strings.TrimPrefix(c.Domain, ".")
		if domain != "" && host != domain && !strings.HasSuffix(host, "."+domain) {
			continue
		}
		if f.Name != "" && c.Name != f.Name {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// SetRawCookies stores cookies given as CDP Network.CookieParam objects.
func (d *DevTools) SetRawCookies(ctx context.Context, cookies []any) error {
	return d.Send(ctx, "", "Storage.setCookies", map[string]any{"cookies": cookies}, nil)
}

// Origin returns the origin of the page open in a tab.
func (d *DevTools) Origin(ctx context.Context, targetID string) (string, error) {
	var res struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := d.Send(ctx, targetID, "Runtime.evaluate",
		map[string]any{"expression": "location.origin", "returnByValue": true}, &res); err != nil {
		return "", err
	}
	if res.Result.Value == "" || res.Result.Value == "null" {
		return "", errors.New("the page open in this tab has no origin, so no storage")
	}
	return res.Result.Value, nil
}

// WebStorage is one origin's localStorage or sessionStorage. Chrome answers
// only for an origin open in the tab, as the page or one of its frames.
type WebStorage struct {
	Origin string
	Local  bool // localStorage rather than sessionStorage
}

func (w WebStorage) params(extra map[string]any) map[string]any {
	p := map[string]any{"storageId": map[string]any{"securityOrigin": w.Origin, "isLocalStorage": w.Local}}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

// StorageItems returns every key and value.
func (d *DevTools) StorageItems(ctx context.Context, targetID string, w WebStorage) (map[string]string, error) {
	var res struct {
		Entries [][2]string `json:"entries"`
	}
	if err := d.Send(ctx, targetID, "DOMStorage.getDOMStorageItems", w.params(nil), &res); err != nil {
		return nil, err
	}
	items := map[string]string{}
	for _, e := range res.Entries {
		items[e[0]] = e[1]
	}
	return items, nil
}

// SetStorageItem writes one key.
func (d *DevTools) SetStorageItem(ctx context.Context, targetID string, w WebStorage, key, value string) error {
	return d.Send(ctx, targetID, "DOMStorage.setDOMStorageItem", w.params(map[string]any{"key": key, "value": value}), nil)
}

// RemoveStorageItem removes one key.
func (d *DevTools) RemoveStorageItem(ctx context.Context, targetID string, w WebStorage, key string) error {
	return d.Send(ctx, targetID, "DOMStorage.removeDOMStorageItem", w.params(map[string]any{"key": key}), nil)
}

// ClearStorage removes every key.
func (d *DevTools) ClearStorage(ctx context.Context, targetID string, w WebStorage) error {
	return d.Send(ctx, targetID, "DOMStorage.clear", w.params(nil), nil)
}

// IndexedDatabase is an IndexedDB database and its object stores.
type IndexedDatabase struct {
	Name    string          `json:"name"`
	Version float64         `json:"version"`
	Stores  json.RawMessage `json:"objectStores"`
}

// IndexedDatabases lists an origin's IndexedDB databases.
func (d *DevTools) IndexedDatabases(ctx context.Context, targetID, origin string) ([]IndexedDatabase, error) {
	var names struct {
		Names []string `json:"databaseNames"`
	}
	if err := d.Send(ctx, targetID, "IndexedDB.requestDatabaseNames", map[string]any{"securityOrigin": origin}, &names); err != nil {
		return nil, err
	}
	var dbs []IndexedDatabase
	for _, name := range names.Names {
		var res struct {
			DB IndexedDatabase `json:"databaseWithObjectStores"`
		}
		if err := d.Send(ctx, targetID, "IndexedDB.requestDatabase",
			map[string]any{"securityOrigin": origin, "databaseName": name}, &res); err != nil {
			return nil, fmt.Errorf("reading database %q: %w", name, err)
		}
		dbs = append(dbs, res.DB)
	}
	return dbs, nil
}

// IndexedRecord is one record of an object store.
type IndexedRecord struct {
	Key   json.RawMessage `json:"key"`
	Value json.RawMessage `json:"value"`
}

// remoteObject is the part of a CDP Runtime.RemoteObject a value is read from.
type remoteObject struct {
	Value       json.RawMessage `json:"value"`
	ObjectID    string          `json:"objectId"`
	Description string          `json:"description"`
}

// IndexedRecords returns up to limit records of an object store after the
// first skip, and whether more follow.
func (d *DevTools) IndexedRecords(ctx context.Context, targetID, origin, database, store string, skip, limit int) ([]IndexedRecord, bool, error) {
	var res struct {
		Entries []struct {
			Key   remoteObject `json:"primaryKey"`
			Value remoteObject `json:"value"`
		} `json:"objectStoreDataEntries"`
		HasMore bool `json:"hasMore"`
	}
	if err := d.Send(ctx, targetID, "IndexedDB.requestData", map[string]any{
		"securityOrigin": origin, "databaseName": database, "objectStoreName": store,
		"skipCount": skip, "pageSize": limit,
	}, &res); err != nil {
		return nil, false, err
	}
	var records []IndexedRecord
	for _, e := range res.Entries {
		records = append(records, IndexedRecord{Key: d.valueOf(ctx, targetID, e.Key), Value: d.valueOf(ctx, targetID, e.Value)})
	}
	return records, res.HasMore, nil
}

// valueOf reads an object out of the page as JSON, falling back to its
// description for what JSON can't hold.
func (d *DevTools) valueOf(ctx context.Context, targetID string, o remoteObject) json.RawMessage {
	if o.ObjectID != "" {
		var res struct {
			Result remoteObject `json:"result"`
		}
		err := d.Send(ctx, targetID, "Runtime.callFunctionOn", map[string]any{
			"objectId": o.ObjectID, "functionDeclaration": "function() { return this }", "returnByValue": true,
		}, &res)
		if err == nil {
			o.Value = res.Result.Value
		}
	}
	if len(o.Value) == 0 {
		o.Value, _ = json.Marshal(o.Description)
	}
	return o.Value
}

// ClearIndexedStore removes every record of an object store.
func (d *DevTools) ClearIndexedStore(ctx context.Context, targetID, origin, database, store string) error {
	return d.Send(ctx, targetID, "IndexedDB.clearObjectStore",
		map[string]any{"securityOrigin": origin, "databaseName": database, "objectStoreName": store}, nil)
}
