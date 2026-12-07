package gateway

import "server/pkg/metrics"

// 网关侧最小指标集（D-04d：/metrics 必须有真实内容）。
// 计数器在包初始化时注册，Admin 进程任何时刻抓取都能看到非空输出。
var (
	loginSuccessTotal     = metrics.Counter("novatrader_admin_login_success_total", "登录成功次数")
	loginFailuresTotal    = metrics.Counter("novatrader_admin_login_failures_total", "账号或密码错误次数")
	loginRateLimitedTotal = metrics.Counter("novatrader_admin_login_rate_limited_total", "登录被限流拒绝次数")
	auditWriteFailures    = metrics.Counter("novatrader_admin_audit_write_failures_total", "审计写入失败次数")
)
