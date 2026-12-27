resource "webbpulse_variable" "region" {
  workspace_id = webbpulse_workspace.example.workspace_id
  key          = "region"
  value        = "us-west-2"
  category     = "terraform"
}

resource "webbpulse_variable" "regions" {
  workspace_id = webbpulse_workspace.example.workspace_id
  key          = "regions"
  value        = jsonencode(["us-west-2", "eu-west-1"])
  hcl          = true
}

variable "cloudflare_api_token" {
  description = "Cloudflare API token, kept out of plan and state files."
  type        = string
  sensitive   = true
  ephemeral   = true
}

resource "webbpulse_variable" "cloudflare_api_token" {
  workspace_id     = webbpulse_workspace.example.workspace_id
  key              = "CLOUDFLARE_API_TOKEN"
  value_wo         = var.cloudflare_api_token
  value_wo_version = 1
  category         = "env"
  sensitive        = true
}
