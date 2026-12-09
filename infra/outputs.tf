output "relay_http_url" {
  description = "Base URL; try /healthz and /stats."
  value       = "http://${aws_lb.relay.dns_name}"
}

output "relay_ws_url" {
  description = "WebSocket endpoint for replicas."
  value       = "ws://${aws_lb.relay.dns_name}/ws"
}

output "dynamodb_table" {
  value = aws_dynamodb_table.ops.name
}

output "log_group" {
  description = "Tail with: aws logs tail <name> --follow"
  value       = aws_cloudwatch_log_group.relay.name
}

output "image" {
  value = local.image
}
