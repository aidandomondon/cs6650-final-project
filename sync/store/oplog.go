// Package store holds the relay's op log.
//
// The relay does not merge or interpret strokes. It only answers two
// questions: "is this op new?" and "which ops does this version vector lack?".
//
// A replica sends its ops in seq order over one connection, so the log only
// accepts the op it expects next from each replica (seq == count). Anything
// else is a duplicate or arrived ahead of a missing op, and is ignored; the
// ack tells the replica where to resume.
package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/aidandomondon/cs6650-final-project/sync/protocol"
)

// OpLog stores ops in memory (db == nil) or in a DynamoDB table with
// partition key "replicaId" (S) and sort key "seq" (N).
type OpLog struct {
	mu    sync.Mutex
	count map[string]int           // replica -> ops held, i.e. the next seq expected
	ops   map[string][]protocol.Op // memory mode only; slice index == seq
	db    *dynamodb.Client         // nil = memory only
	table string
}

// NewMemory returns an in-memory log, for tests and local runs.
func NewMemory() *OpLog {
	return &OpLog{count: map[string]int{}, ops: map[string][]protocol.Op{}}
}

// NewDynamo returns a log backed by a DynamoDB table. It scans the table to
// rebuild the counts, so a restarted relay knows which ops it already holds.
func NewDynamo(ctx context.Context, db *dynamodb.Client, table string) (*OpLog, error) {
	l := &OpLog{count: map[string]int{}, db: db, table: table}

	seen := map[string]map[int]bool{} // replica -> seqs present in the table
	p := dynamodb.NewScanPaginator(db, &dynamodb.ScanInput{
		TableName:                aws.String(table),
		ProjectionExpression:     aws.String("#r, #s"), // keys only
		ExpressionAttributeNames: map[string]string{"#r": "replicaId", "#s": "seq"},
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("scan %s: %w", table, err)
		}
		for _, av := range page.Items {
			var it item
			if err := attributevalue.UnmarshalMap(av, &it); err != nil {
				return nil, err
			}
			if seen[it.ReplicaID] == nil {
				seen[it.ReplicaID] = map[int]bool{}
			}
			seen[it.ReplicaID][it.Seq] = true
		}
	}
	// Count from 0 up to the first missing seq. A failed batch write can leave
	// a hole; anything after it will be resent by the replica.
	for r, seqs := range seen {
		for seqs[l.count[r]] {
			l.count[r]++
		}
	}
	return l, nil
}

// item is one op as stored in DynamoDB. Pixels are kept as a JSON string.
type item struct {
	ReplicaID  string `dynamodbav:"replicaId"`
	Seq        int    `dynamodbav:"seq"`
	Lamport    int    `dynamodbav:"lamport"`
	Pixels     string `dynamodbav:"pixels"`
	ReceivedAt int64  `dynamodbav:"receivedAt"` // unix ms, for debugging
}

// Append stores every op that is the next one expected from its replica and
// ignores the rest. It returns only the newly stored ops, so the relay
// forwards each op once.
func (l *OpLog) Append(ctx context.Context, ops []protocol.Op) ([]protocol.Op, error) {
	// 1. Pick the new ops.
	l.mu.Lock()
	next := map[string]int{}
	var fresh []protocol.Op
	for _, op := range ops {
		if _, ok := next[op.ReplicaID]; !ok {
			next[op.ReplicaID] = l.count[op.ReplicaID]
		}
		if op.Seq == next[op.ReplicaID] {
			fresh = append(fresh, op)
			next[op.ReplicaID]++
		}
	}
	l.mu.Unlock()

	// 2. Save to DynamoDB without holding the lock (it is slow).
	if err := l.save(ctx, fresh); err != nil {
		return nil, err // no ack is sent, so the replica will resend
	}

	// 3. Only now count them as stored, so an ack never covers an unsaved op.
	l.mu.Lock()
	defer l.mu.Unlock()
	var added []protocol.Op
	for _, op := range fresh {
		if op.Seq != l.count[op.ReplicaID] {
			continue // another connection stored it meanwhile
		}
		l.count[op.ReplicaID]++
		if l.db == nil {
			l.ops[op.ReplicaID] = append(l.ops[op.ReplicaID], op)
		}
		added = append(added, op)
	}
	return added, nil
}

// save writes ops to DynamoDB, 25 at a time (the BatchWriteItem limit).
func (l *OpLog) save(ctx context.Context, ops []protocol.Op) error {
	if l.db == nil {
		return nil
	}
	now := time.Now().UnixMilli()
	for i := 0; i < len(ops); i += 25 {
		var reqs []types.WriteRequest
		for _, op := range ops[i:min(i+25, len(ops))] {
			px, err := json.Marshal(op.Pixels)
			if err != nil {
				return err
			}
			av, err := attributevalue.MarshalMap(item{op.ReplicaID, op.Seq, op.Lamport, string(px), now})
			if err != nil {
				return err
			}
			reqs = append(reqs, types.WriteRequest{PutRequest: &types.PutRequest{Item: av}})
		}
		out, err := l.db.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{
			RequestItems: map[string][]types.WriteRequest{l.table: reqs},
		})
		if err != nil {
			return fmt.Errorf("batch write: %w", err)
		}
		if n := len(out.UnprocessedItems[l.table]); n > 0 {
			return fmt.Errorf("batch write: dynamodb throttled %d items", n)
		}
	}
	return nil
}

// Since returns every op the version vector lacks: for each replica r, the
// ops with seq >= vv[r], grouped by replica in seq order.
func (l *OpLog) Since(ctx context.Context, vv protocol.VersionVector) ([]protocol.Op, error) {
	l.mu.Lock()
	missing := map[string]int{} // replica -> first seq the client lacks
	for r, n := range l.count {
		if from := max(vv[r], 0); from < n {
			missing[r] = from
		}
	}
	var out []protocol.Op
	if l.db == nil {
		for r, from := range missing {
			out = append(out, l.ops[r][from:]...)
		}
	}
	l.mu.Unlock()
	if l.db == nil {
		return out, nil
	}

	for r, from := range missing {
		ops, err := l.query(ctx, r, from)
		if err != nil {
			return nil, err
		}
		out = append(out, ops...)
	}
	return out, nil
}

// query fetches replica r's ops with seq >= from from DynamoDB.
func (l *OpLog) query(ctx context.Context, r string, from int) ([]protocol.Op, error) {
	p := dynamodb.NewQueryPaginator(l.db, &dynamodb.QueryInput{
		TableName:                aws.String(l.table),
		KeyConditionExpression:   aws.String("#r = :r AND #s >= :s"),
		ExpressionAttributeNames: map[string]string{"#r": "replicaId", "#s": "seq"},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":r": &types.AttributeValueMemberS{Value: r},
			":s": &types.AttributeValueMemberN{Value: fmt.Sprint(from)},
		},
		ConsistentRead: aws.Bool(true), // must see ops we just acked
	})
	var out []protocol.Op
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("query %s: %w", r, err)
		}
		for _, av := range page.Items {
			var it item
			if err := attributevalue.UnmarshalMap(av, &it); err != nil {
				return nil, err
			}
			op := protocol.Op{ReplicaID: it.ReplicaID, Seq: it.Seq, Lamport: it.Lamport}
			if err := json.Unmarshal([]byte(it.Pixels), &op.Pixels); err != nil {
				return nil, fmt.Errorf("op %s pixels: %w", op.Key(), err)
			}
			out = append(out, op)
		}
	}
	return out, nil
}

// VersionVector returns how many ops the log holds from each replica.
func (l *OpLog) VersionVector() protocol.VersionVector {
	l.mu.Lock()
	defer l.mu.Unlock()
	return protocol.VersionVector(l.count).Copy()
}
