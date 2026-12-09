# The relay's op log. One item per stroke op.
# partition key replicaId + sort key seq
# so "every op from replica r with seq >= n" (catch-up) is a single Query.
resource "aws_dynamodb_table" "ops" {
  name         = "${var.project}-ops"
  billing_mode = "PAY_PER_REQUEST" # no capacity planning; pay per read/write
  hash_key     = "replicaId"
  range_key    = "seq"

  attribute {
    name = "replicaId"
    type = "S"
  }
  attribute {
    name = "seq"
    type = "N"
  }
}
