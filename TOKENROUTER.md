# Codex Gateway 复用的 TokenRouter 源码

本项目有 **33 个 Go 文件复用了 [TokenFlux/TokenRouter v0.10.0](https://github.com/TokenFlux/TokenRouter/tree/b962b1d58ec1e2488113f82d41abb6f4675fb958) 的代码，其中 4 个是测试文件**。来源固定在本机 Docker 镜像对应的[提交 `b962b1d58ec1e2488113f82d41abb6f4675fb958`](https://github.com/TokenFlux/TokenRouter/commit/b962b1d58ec1e2488113f82d41abb6f4675fb958)，对照日期为 2026-12-25。

这部分代码负责 OAuth 授权、密钥生成、Codex 请求转换、HTTP 直连、SSE 处理及额度解析。运行时无需启动 TokenRouter、PostgreSQL、Redis 或 Codex App Server。

## 如何阅读对照表

- **整文件原样**共 5 个，与上游文件逐字节一致。
- **整文件加注**共 3 个，只在开头增加来源、版权和日期说明。
- **整文件适配**共 4 个，仅调整 Go 包名或导入路径，保留完整实现。
- **节选**共 9 个，只取所需的函数或类型，保留的函数与上游一致。
- **节选改写**共 12 个，在裁剪的同时修改了实现或数据结构。

本地路径相对于本项目根目录，上游路径相对于 TokenRouter 的 [`backend/internal/`](https://github.com/TokenFlux/TokenRouter/tree/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal)。点击文件名可分别查看本地文件和固定提交中的原文。

## 网关密钥与鉴权

本地目录为 [`internal/tokenrouter/apikey/`](internal/tokenrouter/apikey/)。

| 本地文件 | 上游文件 | 复用方式 | 用途与改动 |
| --- | --- | --- | --- |
| [`key.go`](internal/tokenrouter/apikey/key.go) | [`apikey/service.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/apikey/service.go#L750-L766) | 节选 | 原样提取 `GenerateAPIKeyString`。本地调用方加上 `sk-codex-` 前缀，密钥主体由 32 字节随机数生成。 |
| [`credential.go`](internal/tokenrouter/apikey/credential.go) | [`apikey/httpapi/authenticate.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/apikey/httpapi/authenticate.go#L151-L169) | 节选改写 | 用 `http.Header` 读取 Bearer 或 `x-api-key`，移除 Google 分支。密钥是否有效由本地数据库判定。 |

## 浏览器授权与令牌刷新

本地目录为 [`internal/oauth/`](internal/oauth/)。

| 本地文件 | 上游文件 | 复用方式 | 用途与改动 |
| --- | --- | --- | --- |
| [`tokenrouter_pkce.go`](internal/oauth/tokenrouter_pkce.go) | [`pkg/oauthpkce/pkce.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/pkg/oauthpkce/pkce.go) | 整文件适配 | 生成授权校验串和 S256 挑战值。仅改包名。 |
| [`tokenrouter_pkce_test.go`](internal/oauth/tokenrouter_pkce_test.go) | [`pkg/oauthpkce/pkce_test.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/pkg/oauthpkce/pkce_test.go) | 整文件适配 | 保留随机数、编码、校验串格式和 RFC 测试向量。仅改包名。 |
| [`tokenrouter_authorize.go`](internal/oauth/tokenrouter_authorize.go) | [`upstream/openai/oauth.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/upstream/openai/oauth.go) | 节选改写 | 保留授权地址、随机 `state` 及令牌元数据解析。使用同包 PKCE 函数，省去独立会话 ID，授权有效期由本地账号映射处理。 |
| [`tokenrouter_authorize_test.go`](internal/oauth/tokenrouter_authorize_test.go) | [`upstream/openai/oauth_test.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/upstream/openai/oauth_test.go) | 整文件适配 | 校验授权链接参数。仅改包名。 |
| [`tokenrouter_client.go`](internal/oauth/tokenrouter_client.go) | [`upstream/openai/oauth_client.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/upstream/openai/oauth_client.go) | 节选改写 | 保留授权码交换和刷新表单。固定授权服务和回调地址，用 `net/http` 禁止重定向，限读 1 MiB，错误不含上游原文。 |
| [`tokenrouter_values.go`](internal/oauth/tokenrouter_values.go) | [`protocol/openai/oauth_values.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/oauth_values.go) | 节选改写 | 保留令牌、用户、组织及套餐字段。兼容多种 `aud` 和 `expires_in` 格式，移除个人访问令牌查询等类型。 |

## 请求转换与工具调用

本地目录为 [`internal/protocol/tokenrouter/openai/`](internal/protocol/tokenrouter/openai/)。

| 本地文件 | 上游文件 | 复用方式 | 用途与改动 |
| --- | --- | --- | --- |
| [`codex_transform.go`](internal/protocol/tokenrouter/openai/codex_transform.go) | [`upstream/openai/codex_transform.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/upstream/openai/codex_transform.go) | 节选改写 | 抽取系统消息，规范工具、工具结果、输入和推理选项。合并辅助函数所在的包，省去图像生成桥接和客户端元数据注入。 |
| [`compatibility_fields.go`](internal/protocol/tokenrouter/openai/compatibility_fields.go) | [`protocol/openai/compatibility_fields.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/compatibility_fields.go) | 节选 | 保留 `prompt` 到 `input` 的兼容转换、`commands` 清理和调用 ID 前缀选择。 |
| [`input_helpers.go`](internal/protocol/tokenrouter/openai/input_helpers.go) | [`protocol/openai/input_helpers.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/input_helpers.go#L125-L132) | 节选 | 仅提取 `IsCodexToolCallItemType`，识别需要规范化的工具调用和结果。 |
| [`responses_features.go`](internal/protocol/tokenrouter/openai/responses_features.go) | [`protocol/openai/responses_features.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/responses_features.go) | 节选 | 保留消息项分类以及时间和视频项识别，避免改写这些历史项的 ID。 |
| [`tool_continuation.go`](internal/protocol/tokenrouter/openai/tool_continuation.go) | [`protocol/openai/tool_continuation.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/tool_continuation.go) | 节选 | 从已解码的请求判断是否保留工具调用引用。未引入整条工具调用记录的校验。 |
| [`tool_schema.go`](internal/protocol/tokenrouter/openai/tool_schema.go) | [`protocol/openai/tool_schema.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/tool_schema.go) | 整文件加注 | 工具参数 JSON Schema 的兼容处理。本地调用 `SanitizeToolParameterTypes` 修正参数类型。 |
| [`image_resources.go`](internal/protocol/tokenrouter/openai/image_resources.go) | [`upstream/openai/image_resources.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/upstream/openai/image_resources.go#L16-L26) | 节选 | 仅取 `FirstNonEmptyString`，供工具和历史消息转换选择非空字段。 |

## 上游请求与会话隔离

本地目录为 [`internal/tokenrouter/upstream/openai/`](internal/tokenrouter/upstream/openai/)。

| 本地文件 | 上游文件 | 复用方式 | 用途与改动 |
| --- | --- | --- | --- |
| [`request_headers.go`](internal/tokenrouter/upstream/openai/request_headers.go) | [`upstream/openai/request_headers.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/upstream/openai/request_headers.go) | 节选改写 | 构建带账号授权的 Responses POST 请求。保留会话隔离，使用应用自身的请求标识，不转发客户端的密钥和任意请求头。 |
| [`session.go`](internal/tokenrouter/upstream/openai/session.go) | [`upstream/openai/provider_identity.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/upstream/openai/provider_identity.go#L99-L114) | 节选改写 | 按网关 Key 的 ID、账号和传入缓存标识派生上游会话标识。账号为空时返回空值，移除旧版隔离逻辑。 |
| [`http_exchange.go`](internal/tokenrouter/upstream/openai/http_exchange.go) | [`upstream/openai/http_exchange.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/upstream/openai/http_exchange.go) | 整文件原样 | 执行 HTTP 请求，控制等待响应头的超时，并在出错或响应体关闭时释放上下文。 |

## 流式响应与结果重建

本地目录为 [`internal/protocol/tokenrouter/`](internal/protocol/tokenrouter/)。

| 本地文件 | 上游文件 | 复用方式 | 用途与改动 |
| --- | --- | --- | --- |
| [`sse/sse.go`](internal/protocol/tokenrouter/sse/sse.go) | [`protocol/sse/sse.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/sse/sse.go) | 整文件加注 | 解析服务端事件流并编码下游事件帧。本地转发器负责设置单帧上限及异常断流处理。 |
| [`openai/response_forward_wire.go`](internal/protocol/tokenrouter/openai/response_forward_wire.go) | [`protocol/openai/response_forward_wire.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/response_forward_wire.go) 和 [`protocol/openai/usage.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/usage.go) | 节选改写 | 复用 `EffectiveOpenAISSEEventType` 和 `BoundedJSONNonNegativeInt` 识别事件、校验计数。保留缓存字段优先级，调整 `OpenAICacheReadTokensFromUsage` 区分缺失值与明确的零值。 |
| [`openai/response_lifecycle.go`](internal/protocol/tokenrouter/openai/response_lifecycle.go) | [`protocol/openai/response_lifecycle.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/response_lifecycle.go) | 整文件加注 | 规范事件序号和响应外层结构，根据状态区分旧版 `response.done` 的成功、失败或未完成结果。 |
| [`openai/response_reconstruction.go`](internal/protocol/tokenrouter/openai/response_reconstruction.go) | [`protocol/openai/response_reconstruction.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/response_reconstruction.go) | 节选 | 保留实时增量累积、完成项收集和终态输出补全。去掉对完整 SSE 内容的二次离线解析。 |
| [`openai/types.go`](internal/protocol/tokenrouter/openai/types.go) | [`protocol/openai/types.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/types.go) | 节选改写 | 保留增量重建所需的五种数据结构，使用标准 JSON 编解码。 |

## 模型列表

| 本地文件 | 上游文件 | 复用方式 | 用途与改动 |
| --- | --- | --- | --- |
| [model_catalogue.go](internal/tokenrouter/upstream/openai/model_catalogue.go) | [provider/provider/model_catalogue.go](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/provider/provider/model_catalogue.go#L686-L838) | 节选改写 | 复用 Codex 模型地址和列表解析、ID 选择、去重与排序。保留可见性过滤，省去其他服务商字段。 |
| [model_catalogue_test.go](internal/tokenrouter/upstream/openai/model_catalogue_test.go) | [provider/provider/model_catalogue_test.go](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/provider/provider/model_catalogue_test.go#L178-L222) | 节选改写 | 保留五组不同目录格式的解析用例，改用标准库断言。 |

## 用量、订阅额度与限流

本地目录为 [`internal/tokenrouter/`](internal/tokenrouter/)。

| 本地文件 | 上游文件 | 复用方式 | 用途与改动 |
| --- | --- | --- | --- |
| [`protocol/openai/quota.go`](internal/tokenrouter/protocol/openai/quota.go) | [`protocol/openai/quota.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/quota.go) | 整文件原样 | 定义上游用量和额度窗口的数据结构。桌面端读取其中的账号额度信息。 |
| [`protocol/openai/codex_limits.go`](internal/tokenrouter/protocol/openai/codex_limits.go) | [`protocol/openai/codex_limits.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/codex_limits.go) | 整文件原样 | 按窗口时长区分短期和周额度，保持各自的使用比例与重置时间相匹配。 |
| [`protocol/openai/codex_limits_test.go`](internal/tokenrouter/protocol/openai/codex_limits_test.go) | [`protocol/openai/codex_limits_test.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/protocol/openai/codex_limits_test.go) | 整文件原样 | 验证额度窗口排序、缺失时长等边界情况。 |
| [`upstream/openai/codex_usage_headers.go`](internal/tokenrouter/upstream/openai/codex_usage_headers.go) | [`upstream/openai/codex_usage_headers.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/upstream/openai/codex_usage_headers.go) | 整文件适配 | 从响应头提取用量、时长和重置秒数。仅调整导入路径。 |
| [`upstream/openai/usage_limit_error.go`](internal/tokenrouter/upstream/openai/usage_limit_error.go) | [`upstream/openai/usage_limit_error.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/upstream/openai/usage_limit_error.go) | 整文件原样 | 网关调用 `ParseUsageLimitResetTime`，在 HTTP 429 时从错误体获取重置时间。 |
| [`upstream/openai/reset.go`](internal/tokenrouter/upstream/openai/reset.go) | [`provider/openai_usage_limit.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/provider/openai_usage_limit.go#L36-L94) | 节选 | 提取 `OpenAI429ResetTime`。当重试时间和错误体信息不足时，根据窗口用量和响应头估算重试时间，省去套餐写回。 |
| [`tokenrouter_rates.go`](internal/gateway/tokenrouter_rates.go) | [`usage/postgres/group_model_metrics_repo.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/usage/postgres/group_model_metrics_repo.go#L509-L533) | 节选 | 复用 `cacheHitRateFloatPtr` 以输入 Token 加权计算缓存命中率，复用 `weightedAverageFloatPtr` 计算平均耗时。 |
| [`tokenrouter_trend.go`](internal/gateway/tokenrouter_trend.go) | [`usage/log_types.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/usage/log_types.go#L238-L246) 和 [`usage/postgres/usage_log_repo_trend.go`](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/backend/internal/usage/postgres/usage_log_repo_trend.go#L31-L100) | 节选改写 | 将 `APIKeyUsageTrendPoint` 和 `GetAPIKeyUsageTrend` 的分组查询改为读取本地 SQLite 每日汇总。保留所有有请求的密钥，补齐空白日期，增加已知用量样本数，避免重复累加缓存。 |

## 桌面应用负责的部分

- [浏览器回调](internal/oauth/login.go)与[账号映射](internal/oauth/token.go)处理本机授权、回调校验和账号身份一致性。应用单独发起浏览器授权，不读取 Codex CLI 登录缓存。
- [网关入口](internal/gateway/http.go)和[本地存储](internal/gateway/store.go)负责密钥状态、并发控制、SQLite 记录和 Windows DPAPI 凭据保护。[上游客户端](internal/gateway/client.go)限定请求目标，协调令牌刷新，查询模型和额度。
- [请求适配](internal/protocol/request.go)、[响应转发](internal/protocol/relay.go)和 [Chat 格式转换](internal/protocol/chat.go)将上述组件接到本地 API。多轮请求由调用方携带历史，当前不支持 `previous_response_id` 形式的服务端续接。
- [用量解析](internal/protocol/usage.go)合并流式响应中的累计值。[本地统计](internal/gateway/usage.go)在 SQLite 中按日、密钥和模型汇总，给[用量统计页](frontend/usage.js)提供有效样本数、Token 构成及缓存命中率。

## 版权与许可证

上表所列 TokenRouter 原始代码的版权声明为 **Copyright (c) 2026 Wesley Liddick & TokenFlux**。根据[上游许可说明](https://github.com/TokenFlux/TokenRouter/blob/b962b1d58ec1e2488113f82d41abb6f4675fb958/README.md#license)，这些代码适用 **GNU Lesser General Public License v3.0 or later（LGPL-3.0-or-later）**。本项目随附 [COPYING.LESSER](COPYING.LESSER) 和 [COPYING](COPYING)，分别为 GNU LGPL 第 3 版和 GNU GPL 第 3 版全文。
