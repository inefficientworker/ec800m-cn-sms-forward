package datastore

import (
	"context"
	"testing"
	"time"

	"smsback/jsontypes"
)

func openTestStore(t *testing.T) *DataStore {
	t.Helper()
	ds, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	return ds
}

func TestDataStoreCRUDAndQuery(t *testing.T) {
	ds := openTestStore(t)
	ctx := context.Background()

	base := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	samples := []SMS{
		{Direction: Receive, Time: jsontypes.Time(base), Peer: "10086", Content: "您的验证码是 482910，5分钟内有效"},
		{Direction: Send, Time: jsontypes.Time(base.Add(1 * time.Minute)), Peer: "10086", Content: "CXLL"},
		{Direction: Receive, Time: jsontypes.Time(base.Add(2 * time.Minute)), Peer: "13800138000", Content: "晚上一起吃饭吗？"},
		{Direction: Receive, Time: jsontypes.Time(base.Add(3 * time.Minute)), Peer: "106901234567", Content: "【测试银行】验证码 993102，切勿泄露给他人"},
	}

	insertedIDs := make([]int, 0, len(samples))
	for _, s := range samples {
		stored, err := ds.Insert(ctx, s)
		if err != nil {
			t.Fatalf("insert %+v: %v", s, err)
		}
		if stored.ID <= 0 {
			t.Fatalf("expected positive ID, got %d", stored.ID)
		}
		insertedIDs = append(insertedIDs, stored.ID)
	}

	// Verify phone normalization on stored row
	byPeer, err := ds.LatestByPeer(ctx, "13800138000", 10, 0)
	if err != nil {
		t.Fatalf("LatestByPeer: %v", err)
	}
	if len(byPeer) != 1 || byPeer[0].Peer != "+8613800138000" {
		t.Fatalf("unexpected LatestByPeer result: %+v", byPeer)
	}

	// Verify multi-term AND + exclude search
	res, err := ds.Query(ctx, QueryOptions{
		Query:     `验证码 -银行`,
		SortBy:    "time",
		SortOrder: "desc",
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if res.Total != 1 || len(res.Items) != 1 || res.Items[0].Peer != "10086" {
		t.Fatalf("unexpected filtered result: %+v", res)
	}

	// Verify direction filter + sort by length asc
	rx := Receive
	resLen, err := ds.Query(ctx, QueryOptions{
		Direction: &rx,
		SortBy:    "length",
		SortOrder: "asc",
	})
	if err != nil {
		t.Fatalf("Query length sort: %v", err)
	}
	if resLen.Total != 3 || resLen.Items[0].Peer != "+8613800138000" {
		t.Fatalf("expected shortest incoming first, got %+v", resLen.Items)
	}

	// Verify time range filter
	tFrom := base.Add(1 * time.Minute).Unix()
	tTo := base.Add(2 * time.Minute).Unix()
	resTime, err := ds.Query(ctx, QueryOptions{
		TimeFrom: &tFrom,
		TimeTo:   &tTo,
	})
	if err != nil {
		t.Fatalf("Query time range: %v", err)
	}
	if resTime.Total != 2 {
		t.Fatalf("expected 2 items in time range, got %d", resTime.Total)
	}

	// Verify conversations grouping
	convs, err := ds.ListConversations(ctx, "", nil)
	if err != nil {
		t.Fatalf("ListConversations: %v", err)
	}
	if len(convs) != 3 {
		t.Fatalf("expected 3 conversations, got %d", len(convs))
	}
	if convs[0].Peer != "106901234567" {
		t.Fatalf("expected latest conversation 106901234567, got %s", convs[0].Peer)
	}
	// Check 10086 counts
	var found10086 *ConversationSummary
	for i := range convs {
		if convs[i].Peer == "10086" {
			found10086 = &convs[i]
		}
	}
	if found10086 == nil || found10086.TotalCount != 2 || found10086.ReceiveCount != 1 || found10086.SendCount != 1 {
		t.Fatalf("unexpected 10086 summary: %+v", found10086)
	}

	// Verify stats
	st, err := ds.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if st.Total != 4 || st.Received != 3 || st.Sent != 1 || st.Peers != 3 {
		t.Fatalf("unexpected stats: %+v", st)
	}

	// Verify batch delete
	deleted, err := ds.DeleteBatch(ctx, insertedIDs[:2])
	if err != nil {
		t.Fatalf("DeleteBatch: %v", err)
	}
	if deleted != 2 {
		t.Fatalf("expected 2 deleted, got %d", deleted)
	}
}
