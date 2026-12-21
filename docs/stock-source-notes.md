# 股票数据源与商用范围

2026-12-21，对照 [tick-stock-panel 的源码版本 3e34d24](https://github.com/shy3130/tick-stock-panel/tree/3e34d2437efbe7d26c1c39aed3ad407e78b5bb17)。本次仅做调研，Roundpen 没有引入其代码、引擎或服务账号。

## 工作台如何取数

| 用途 | 实现与证据 |
| --- | --- |
| 默认行情源 | [注册表](https://github.com/shy3130/tick-stock-panel/blob/3e34d2437efbe7d26c1c39aed3ad407e78b5bb17/backend/app/data_providers/registry.py)默认 TickFlow。[客户端](https://github.com/shy3130/tick-stock-panel/blob/3e34d2437efbe7d26c1c39aed3ad407e78b5bb17/backend/app/tickflow/client.py)区分免费历史日线和需要 Key 的接口。 |
| 持续检查 | [配置文档](https://github.com/shy3130/tick-stock-panel/blob/3e34d2437efbe7d26c1c39aed3ad407e78b5bb17/docs/configuration.md)说明未配置 Key 时可用历史日线。配置免费档 Key 后，该项目允许监控前 5 个自选标的，最短刷新 6 秒。该限制只描述该项目的适配。 |
| 可选 A 股源 | [扶摇适配器](https://github.com/shy3130/tick-stock-panel/blob/3e34d2437efbe7d26c1c39aed3ad407e78b5bb17/backend/app/plugins/fuyao/provider.py)使用独立 Key，提供快照、日线、复权因子和财务。还显式换算涨跌幅和成交量单位。 |
| 自带接口 | [自定义数据源文档](https://github.com/shy3130/tick-stock-panel/blob/3e34d2437efbe7d26c1c39aed3ad407e78b5bb17/docs/custom-data-source.md)按数据集声明能力。日线、实时行情、复权、财报可拆分选型。 |
| 市场范围 | [TickFlow 文档](https://docs.tickflow.org/zh-Hans)列出 A 股、港股、美股的行情和日线，分钟线只列 A 股。供应商支持的范围和工作台自身实现要分别核对。 |

## 对 Roundpen 的建议

优先验证用户自带 TickFlow Key，由 NAS 直连。每人独立配置，整机共享软件权益。不要把一个平台 Key 放入客户端或交给不同用户共享。上线前用三个市场的样本核对代码、交易时间、时区、币种、复权、停牌处理和延迟。商业版应按允许的使用场景分别开通盘中提醒、历史回放、跨用户展示、外部模型分析和通知，避免在授权源失效时自动改用公开接口。

- [项目许可说明](https://github.com/shy3130/tick-stock-panel/tree/3e34d2437efbe7d26c1c39aed3ad407e78b5bb17#许可)将工作台 MIT 许可与 Tivelo 系列及第三方数据权限分开。不能把整个项目视为已获商用许可。
- [TickFlow 服务协议](https://tickflow.org/legal/terms-of-service.md)第四、五条允许合规商业使用，禁止分享 Key 和未经授权转售数据。正式接入前应确认同一 NAS 多用户、本地缓存、自动衍生提醒和向第三方传输的范围。
- [上交所交易规则](https://www.sse.com.cn/lawandrules/sselawsrules2025/trade/universal/c/c_20260424_10816492.shtml)涉及交易信息使用和传播限制。[东方财富法律声明](https://about.eastmoney.com/home/legal)对复制和传播有明确限制。低频、本地、免费试用均不能单独证明授权。
- [证监会关于荐股软件的说明](https://www.csrc.gov.cn/csrc/c100210/c1498852/content.shtml)提示应核对提供投资建议的业务资质。规则由用户设置，提醒只报告事实，避免输出推荐标的和交易指令。风险提示不能代替合规审查。
