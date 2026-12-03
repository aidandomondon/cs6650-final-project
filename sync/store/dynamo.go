package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/aidandomondon/cs6650-final-project/sync/protocol"
)

// DynamoAPI is the subset of the DynamoDB client the store uses. *dynamodb.Client
// satisfies it; tests can substitute a fake.
type DynamoAPI interface {
	BatchWriteItem(ctx context.Context, in *dynamodb.BatchWriteItemInput, opts ...func(*dynamodb.Options)) (*dynamodb.BatchWriteItemOutput, error)
	Query(ctx context.Context, in *dynamodb.QueryInput, opts ...func(*dynamodb.Options)) (*dynamodb.QueryOutput, error)
	Scan(ctx context.Context, in *dynamodb.ScanInput, opts ...func(*dynamodb.Options)) (*dynamodb.ScanOutput, error)
}

// Dynamo is a Store backed by a DynamoDB table with partition key "replicaId" (S), sort key "seq" (N)
//
// "ops from replica r with seq >= n is a single Query.
//
// The contiguous version vector is cached in memory and rebuilt from the
// table by Load when the relay starts.
type Dynamo struct {
	db    DynamoAPI
	table string
	t     *tracker
}

// item is one op as stored in DynamoDB. Pixels are a JSON string: compact,
// and avoids DynamoDB's verbose nested-list encoding.
type item struct {
	ReplicaID  string `dynamodbav:"replicaId"`
	Seq        int    `dynamodbav:"seq"`
	Lamport    int    `dynamodbav:"lamport"`
	Pixels     string `dynamodbav:"pixels"`
	ReceivedAt int64  `dynamodbav:"receivedAt"` // unix ms, for debugging/metrics
}

const batchLimit = 25 // DynamoDB BatchWriteItem maximum

func NewDynamo(db DynamoAPI, table string) *Dynamo {
	return &Dynamo{db: db, table: table, t: newTracker()}
}

// Load rebuilds the in-memory version vector from the table. Call once at
// startup, before serving clients. It scans only the key attributes.
func (d *Dynamo) Load(ctx context.Context) error {
	p := dynamodb.NewScanPaginator(d.db, &dynamodb.ScanInput{
		TableName:                aws.String(d.table),
		ProjectionExpression:     aws.String("#r, #s"),
		ExpressionAttributeNames: map[string]string{"#r": "replicaId", "#s": "seq"},
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("scan %s: %w", d.table, err)
		}
		for _, av := range page.Items {
			var it item
			if err := attributevalue.UnmarshalMap(av, &it); err != nil {
				return err
			}
			d.t.mark(it.ReplicaID, it.Seq)
		}
	}
	return nil
}

func (d *Dynamo) Append(ctx context.Context, ops []protocol.Op) ([]protocol.Op, error) {
	fresh := d.t.filterNew(ops)
	now := time.Now().UnixMilli()
	for start := 0; start < len(fresh); start += batchLimit {
		chunk := fresh[start:min(start+batchLimit, len(fresh))]
		reqs := make([]types.WriteRequest, 0, len(chunk))
		for _, op := range chunk {
			px, err := json.Marshal(op.Pixels)
			if err != nil {
				return nil, err
			}
			av, err := attributevalue.MarshalMap(item{op.ReplicaID, op.Seq, op.Lamport, string(px), now})
			if err != nil {
				return nil, err
			}
			reqs = append(reqs, types.WriteRequest{PutRequest: &types.PutRequest{Item: av}})
		}
		if err := d.batchWrite(ctx, reqs); err != nil {
			return nil, err
		}
	}
	// Only after the write succeeded do we count the ops as stored, so an
	// ack never covers an op that is not durable.
	var stored []protocol.Op
	for _, op := range fresh {
		if d.t.mark(op.ReplicaID, op.Seq) {
			stored = append(stored, op)
		}
	}
	return stored, nil
}

// batchWrite retries unprocessed items (DynamoDB returns these when throttled).
func (d *Dynamo) batchWrite(ctx context.Context, reqs []types.WriteRequest) error {
	backoff := 20 * time.Millisecond
	for attempt := 0; len(reqs) > 0; attempt++ {
		if attempt == 8 {
			return fmt.Errorf("batch write: %d items still unprocessed", len(reqs))
		}
		out, err := d.db.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{
			RequestItems: map[string][]types.WriteRequest{d.table: reqs},
		})
		if err != nil {
			return fmt.Errorf("batch write: %w", err)
		}
		reqs = out.UnprocessedItems[d.table]
		if len(reqs) > 0 {
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return ctx.Err()
			}
			backoff *= 2
		}
	}
	return nil
}

func (d *Dynamo) Since(ctx context.Context, vv protocol.VersionVector) ([]protocol.Op, error) {
	var out []protocol.Op
	for r, from := range d.t.lacking(vv) {
		p := dynamodb.NewQueryPaginator(d.db, &dynamodb.QueryInput{
			TableName:                aws.String(d.table),
			KeyConditionExpression:   aws.String("#r = :r AND #s >= :s"),
			ExpressionAttributeNames: map[string]string{"#r": "replicaId", "#s": "seq"},
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":r": &types.AttributeValueMemberS{Value: r},
				":s": &types.AttributeValueMemberN{Value: fmt.Sprint(from)},
			},
			ConsistentRead: aws.Bool(true), // must see ops we just acked
		})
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
	}
	sortOps(out)
	return out, nil
}

func (d *Dynamo) VersionVector() protocol.VersionVector { return d.t.versionVector() }
