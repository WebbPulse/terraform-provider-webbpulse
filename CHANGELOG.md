# Changelog

## 0.5.0

- `webbpulse_variable` gains the write-only `value_wo` argument and its
  `value_wo_version` companion (Terraform 1.11 or later). Every create
  and in-place update sends the configured value, and changing
  `value_wo_version` triggers an update. The value never lands in the resource's
  plan or state; feed it from an ephemeral variable, since Terraform records an
  ordinary one in a saved plan file. Refresh never reads it back, even for a non-sensitive
  variable the API would return. `value` is now optional, and exactly one of
  `value` and `value_wo` must be set. Moving an existing variable from `value`
  to `value_wo` is an in-place update that clears `value` from state.
