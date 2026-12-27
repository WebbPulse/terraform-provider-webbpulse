resource "webbpulse_run_trigger" "network_to_app" {
  upstream_workspace_id   = webbpulse_workspace.network.workspace_id
  downstream_workspace_id = webbpulse_workspace.app.workspace_id
  watched_outputs         = ["vpc_id", "private_subnet_ids"]
}

resource "webbpulse_run_trigger" "any_output" {
  upstream_workspace_id   = webbpulse_workspace.network.workspace_id
  downstream_workspace_id = webbpulse_workspace.dns.workspace_id
}
