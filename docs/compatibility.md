# Compatibility and limitations / 兼容性与边界

Updated 2026-09-14. **v0.3.18** remains the accepted release; **v0.3.19** is a
published prerelease with a verified management-page rollout on stock CPA
v7.3.0. Full account/data-plane acceptance is still pending. Build
compatibility, source-level smoke tests and exact-asset live acceptance are
different claims. Do not extrapolate one tested deployment to all accounts,
proxies, future CPA versions or credential types.

## Version map

| Item | Current baseline | Meaning |
| --- | --- | --- |
| Recommended plugin and sidecar | v0.3.18 | [Immutable assets and acceptance](releases/v0.3.18.md) |
| Current prerelease | v0.3.19 | Exact assets and management-page rollout passed on stock CPA v7.3.0; account/model/quota/proxy acceptance is pending; [record](releases/v0.3.19.md) |
| CPA SDK used to compile the plugin | v7.2.146 | Build baseline, not a promise for every newer runtime |
| Exact stock CPA runtime accepted for v0.3.18 | v7.2.152 | Native PAT acceptance; see the recorded test scope |
| Bundled CPA image example | v7.2.146 | Older example baseline; explicitly select and test the CPA image you deploy |
| Portable plugin targets | Linux amd64 / arm64, GLIBC 2.17 | Release ABI checks on both architectures; the recorded production smoke is amd64 |
| Go toolchain baseline | 1.26.6 | Both modules and build paths must move together |

## Credential paths

| Capability | Managed PAT | Agent Identity JWT | Ordinary CPA OAuth |
| --- | --- | --- | --- |
| Credential import/storage | Encrypted sidecar store + native CPA auth file | Encrypted sidecar store + plugin projection | Owned by CPA, untouched |
| Model transport | CPA native `codex` executor, no sidecar model hop | Sidecar required for dynamic AgentAssertion | Owned by CPA |
| Enable/disable, proxy, note, priority | Native file-backed controls; tested across synchronization/restart | Do not assume identical file-backed controls | Owned by CPA |
| User-Agent and identity remapping | CPA applies its native policy | Scoped bridge compatibility; not full parity | Owned by CPA |
| WebSocket | Requires a WS client **and** the selected credential's flag | Separate sidecar transport; not covered by all PAT acceptance | Owned by CPA |
| Quota | Native CPA path; respect the credential's current proxy | Dynamic authorization may require the bridge | Owned by CPA |

Sidecar storage is encrypted, but CPA's `access_token` contains the upstream
credential for native compatibility. Protect the CPA auth directory and backups
as plaintext secrets. See [security policy](../SECURITY.md).

## Reset credits: counts are not details

Read-only checks on 2026-09-08 found PAT detail requests rejected with
`401 / rejected_by_access_enforcement / no_matching_rule`, while the usage
endpoint still exposed aggregate counts. The sidecar's compatible fallback is:

```json
{"credits": null, "available_count": 3, "applicable_available_count": 0}
```

This is an illustrative response shape, **not a promised balance**.

- `available_count` is the banked count: every stored reset credit.
  `applicable_available_count`, when present, is how many of those credits can
  be used against the current quota window. Zero means none are usable now,
  even when the banked count is greater than zero.
- `credits: null` means detail is unavailable. `credits: []` means a successful
  empty detail list. Do not treat them as equivalent.
- A summary-only response (`credits: null` plus counts) does not include grant
  times, expiry times, or credit IDs. Individual selection is unavailable.
  Do not substitute the quota window's reset time, and do not describe a
  missing date as a credit that never expires.
- Selection is offered when the payload includes the credit ID. A per-credit
  date is shown only when that timestamp is present. An expired credit is not
  selectable. A credit ID with no timestamp can still be selected, but its date
  stays unavailable and is not treated as never expiring.
- The optional [management overlay](../management-overlay/README.md) shows that
  explanation and can select a credit when an ID was returned, whether or not
  a date was returned. It is not included by merely installing the `.so`, and it does not
  replace CPA's credential controls. Live redemption is not part of acceptance.
- The direct sidecar `POST /v0/management/api-call` wrapper returns the upstream
  JSON in `body`. The authenticated CPA plugin route
  `POST /v0/management/codex-agent-identity/api-call` crosses CPA's management
  sanitizer (`pluginhost.ServeManagementHTTP` → `htmlsanitize.JSONBodyIfLikely`
  on stock CPA v7.2.152), which rewrites quotes inside JSON strings to `&#34;`.
  This repository adapts only that plugin response, with the same `)]}',\n`
  prefix already used by the UI bridge, so the sanitizer leaves the bytes
  unchanged. Resource routes stay passive and are not prefixed. Consumers strip
  the prefix and require the inner body to parse as JSON; they do not
  HTML-decode, because a literal `&#34;` or `&amp;` in user data must survive.
  HTTP 200 alone is not quota-data acceptance.

**Never consume a reset credit to diagnose quota visibility.** No reset-credit
consumption is authorized by these instructions.

## Installation boundary

The Plugin Store downloads a `.so`; it does not provision Docker services,
secrets, networks or durable storage. The v0.3.19 candidate embeds the
management page in the `.so`, so a browser-facing same-origin sidecar route is
no longer required by that candidate. The accepted v0.3.18 still requires the
route. In both lines, the separately deployed sidecar, matching Management key
and private CPA-to-sidecar connectivity remain prerequisites. Follow
[getting started](getting-started.md), then test your exact CPA image before
upgrading production.

中文：PAT 尽量走 CPA 原生路径，JWT 仍需动态签名桥接，两者不能混称完全原生。
只有数量时，已存储数量不等于当前可使用数量；`credits: null` 不是空列表。
发放时间、过期时间和指定某一张券都不可用，不能把额度窗口的重置时间当成券的日期，
也不能把缺少日期说成永不过期。插件管理路由的 JSON 保护只作用于 CPA 认证管理响应，
资源路由和 sidecar 直连包装保持原样；消费者确认正文是 JSON，而不做 HTML 反转义。
功能兼容不等于绕过上游权限。
