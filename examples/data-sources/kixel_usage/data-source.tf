data "kixel_usage" "monthly" {
  project_id  = kixel_project.example.id
  granularity = "month"
  from        = "2026-01-01T00:00:00Z"
  to          = "2026-02-01T00:00:00Z"
}

output "cost_micros" {
  value = sum(concat([0], [for item in data.kixel_usage.monthly.items : item.cost_micros]))
}
