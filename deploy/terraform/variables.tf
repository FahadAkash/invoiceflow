variable "project_id" {
  type        = string
  description = "GCP project ID for InvoiceFlow deployment"
}

variable "region" {
  type        = string
  default     = "asia-southeast1"
  description = "GCP region (Singapore near Malaysia)"
}

variable "db_tier" {
  type    = string
  default = "db-custom-2-8192"
}
