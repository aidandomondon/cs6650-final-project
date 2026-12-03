package store

import (
	"context"
	"sort"
	"strconv"
	"sync"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// fakeDynamo is a minimal in-memory DynamoDB supporting exactly the calls the
// Dynamo store makes. Real-DynamoDB testing happens against the deployed table.
type fakeDynamo struct {
	mu    sync.Mutex
	items map[string]map[int]map[string]types.AttributeValue // replicaId -> seq -> item
	calls int
}

func newFakeDynamo() *fakeDynamo {
	return &fakeDynamo{items: map[string]map[int]map[string]types.AttributeValue{}}
}

func keyOf(it map[string]types.AttributeValue) (string, int) {
	r := it["replicaId"].(*types.AttributeValueMemberS).Value
	s, _ := strconv.Atoi(it["seq"].(*types.AttributeValueMemberN).Value)
	return r, s
}

func (f *fakeDynamo) BatchWriteItem(_ context.Context, in *dynamodb.BatchWriteItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.BatchWriteItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	out := &dynamodb.BatchWriteItemOutput{UnprocessedItems: map[string][]types.WriteRequest{}}
	for table, reqs := range in.RequestItems {
		if len(reqs) > 25 {
			panic("batch larger than 25")
		}
		for i, req := range reqs {
			// Every 3rd call leaves the last item unprocessed, to exercise retries.
			if f.calls%3 == 0 && i == len(reqs)-1 {
				out.UnprocessedItems[table] = append(out.UnprocessedItems[table], req)
				continue
			}
			r, s := keyOf(req.PutRequest.Item)
			if f.items[r] == nil {
				f.items[r] = map[int]map[string]types.AttributeValue{}
			}
			f.items[r][s] = req.PutRequest.Item
		}
	}
	return out, nil
}

func (f *fakeDynamo) Query(_ context.Context, in *dynamodb.QueryInput, _ ...func(*dynamodb.Options)) (*dynamodb.QueryOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := in.ExpressionAttributeValues[":r"].(*types.AttributeValueMemberS).Value
	from, _ := strconv.Atoi(in.ExpressionAttributeValues[":s"].(*types.AttributeValueMemberN).Value)
	var seqs []int
	for s := range f.items[r] {
		if s >= from {
			seqs = append(seqs, s)
		}
	}
	sort.Ints(seqs)
	out := &dynamodb.QueryOutput{}
	for _, s := range seqs {
		out.Items = append(out.Items, f.items[r][s])
	}
	return out, nil
}

func (f *fakeDynamo) Scan(_ context.Context, _ *dynamodb.ScanInput, _ ...func(*dynamodb.Options)) (*dynamodb.ScanOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := &dynamodb.ScanOutput{}
	for _, bySeq := range f.items {
		for _, it := range bySeq {
			out.Items = append(out.Items, it)
		}
	}
	return out, nil
}
