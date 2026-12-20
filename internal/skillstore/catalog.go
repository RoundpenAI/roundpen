// Package skillstore serves first-party skill packs. Only the public listing
// and samples are sent before a user requests an authorized workflow.
package skillstore

type sample struct {
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Label  string `json:"label"`
}
type skill struct {
	Title  string `json:"title"`
	prompt string
}
type product struct {
	SKU      string   `json:"sku"`
	Name     string   `json:"name"`
	Category string   `json:"category"`
	Summary  string   `json:"summary"`
	Amount   int64    `json:"amount"`
	Preview  bool     `json:"preview"`
	Input    string   `json:"input"`
	Report   string   `json:"report"`
	Samples  []sample `json:"samples"`
	Skills   []skill  `json:"skills"`
	trial    string
}

var catalog = []product{
	{SKU: "stock", Name: "股票研究", Category: "金融", Amount: 4900,
		Summary: "比较两期公告，整理自选公司的变化和原文出处。",
		Input:   "请粘贴公司名、报告期和公告原文，保留页码。仅做资料整理，不提供实时行情或买卖建议。",
		Report:  "海禾科技 · 公告变化周报",
		Samples: []sample{{"新增在建项目", "本期第 16 页新增西区厂房，上期第 14 页未列示。", "新增"}, {"研发费用口径", "本期第 21 页调整统计范围，暂不计算同比。", "待核对"}, {"供应商明细", "两期均未披露名单，无法判断是否变化。", "缺资料"}},
		trial:   "请对我提供的一家公司的两段公告做一次对比，列出关键变化、两处原文和无法判断的内容，不推测股价，不给交易建议。",
		Skills: []skill{
			{"两期公告对比", "逐项对齐公司、期间、单位和会计口径。用表格列出项目、前值、后值、变化、两处引文及页码。口径改变或基数为零时不计算增幅。把新增、修订和无法比较的项分开。"},
			{"自选股周报", "按公司、公告日期、标题、版本合并重复公告，修订稿标记所替代版本。按公司列出本周新增事实、量化变化、待复核事项、原文出处和数据截止时间。没有覆盖的公司标记资料不足。"},
			{"财报数据核对", "提取期间、币种、单位、收入、利润和经营现金流，交叉核对摘要和主表，列出差异与计算依据。输出一份可复制到表格的核对清单。以上任务均只做资料整理。"},
		}},
	{SKU: "bid", Name: "投标自查", Category: "办公", Amount: 9900,
		Summary: "逐项核对招标要求和响应材料，定位遗漏与冲突。",
		Input:   "请粘贴招标要求、响应正文和附件清单，保留文件名及页码。请勿提交未获授权的资料，结论须人工复核。",
		Report:  "园区运维项目 · 响应核对表",
		Samples: []sample{{"营业执照", "招标文件第 6 页，响应附件一第 2 页有对应材料。", "已定位"}, {"服务响应时间", "招标要求 4 小时内，技术方案第 8 页承诺 8 小时。", "有冲突"}, {"授权委托书", "招标文件第 17 页要求提供，已选材料中未找到。", "待补件"}},
		trial:   "只核对我指定的三条招标要求，逐条列出要求原文、响应依据和待补材料，注明仅检查所选内容。不要给出整份文件合格结论。",
		Skills: []skill{
			{"响应逐项核对", "逐条编号提取招标文件的强制条件、资格项、评分项和时间要求。对照全部已提供响应材料，输出要求及出处、响应及出处、已定位/冲突/未定位/不可读、建议动作。单列未读范围。"},
			{"资质与附件清单", "按主体、证书名称、有效期、签章和份数建立核对清单。区分缺失、内容不一致和证据不足。先列临近截止时间的阻塞项，然后输出可复制到 Excel 的制表符分隔表。"},
			{"补件复查", "对照上次核对表和本次新增或修订材料，逐项标记已补、有冲突、未解决和本次未核。保留前后证据及页码，列出仍需负责人确认的事项。"},
		}},
	{SKU: "event", Name: "活动策划", Category: "运营", Input: "填写活动主题、日期、人数、预算和场地。只需人数与角色，无需提交真实联系方式。",
		Summary: "从聚会筹备到现场分工，生成执行表和预算清单。",
		Report:  "周末读书会 · 现场执行表",
		Samples: []sample{{"13:30 · 场地布置", "场务核对投影、座位和备用电源。", "场务"}, {"14:00 · 签到", "接待组按报名编号核对 24 位到场者。", "接待"}, {"15:30 · 交流与收尾", "收集读书笔记，确认场地归还和费用凭证。", "主持"}},
		Skills: []skill{
			{"活动执行表", "根据目标和受众，生成从筹备到散场的倒排时间表。按时间、环节、负责人角色、物料、验收标准、备选方案列出。标明还需确认的场地限制。"},
			{"预算与采购", "按固定支出和按人支出分类，列出物品、数量、单价、小计与来源，给出总额、机动金额和超支调整顺序。未提供报价时列为估算。"},
			{"签到与复盘", "按匿名编号核对报名、签到、候补，去重后算出席率。整理反馈主题、下次可改进事项、负责人角色和期限，不向任何人发消息。"},
		}},
	{SKU: "video", Name: "自媒体运营", Category: "运营", Preview: true, Amount: 6900,
		Summary: "把访谈字幕整理成短视频选题、片段和口播稿。", Input: "粘贴自有视频的带时间码字幕。", Report: "手作访谈 · 切片建议",
		Samples: []sample{{"从材料到成品", "00:18–00:52，保留选材和第一遍打磨的对比。", "34 秒"}, {"新手常见问题", "03:10–03:55，解释两种工具各自的适用范围。", "45 秒"}},
		trial:   "从我提供的字幕里选出一个适合独立成片的片段，注明时间码，给出原创标题、开场和口播稿。"},
	{SKU: "office", Name: "企业办公", Category: "办公", Preview: true, Amount: 4900, Summary: "汇总多份经营材料，把异常和待办整理成简报。", Input: "粘贴已脱敏的月度数据及口径。", Report: "门店月报 · 核对摘要",
		Samples: []sample{{"营业额汇总", "两家门店合计 48 万元，另有一家未报。", "待补报"}, {"时间范围", "东区按自然月统计，西区按四周统计。", "需统一"}},
		trial:   "请将提供的门店数据整理为一页月报，注明数据口径、缺报项和负责人待办。"},
	{SKU: "insurance", Name: "保险服务", Category: "金融", Preview: true, Amount: 9900, Summary: "归纳保单条款、责任范围与续期日期。", Input: "仅提供脱敏条款，不要提交身份证、健康记录等个人信息。", Report: "家庭保单 · 条款索引",
		Samples: []sample{{"续期日期", "保单甲第 2 页列明次年 6 月 1 日。", "待提醒"}, {"责任范围", "两份条款的适用范围不同，需人工核对原文。", "待复核"}},
		trial:   "从脱敏条款中整理责任、除外事项、续期日及其原文出处，不判断是否赔付或推荐产品。"},
	{SKU: "sales", Name: "展会与销售跟进", Category: "运营", Preview: true, Amount: 7900, Summary: "合并展会洽谈记录，提取需求和下一步行动。", Input: "请用编号代替客户姓名和联系方式。", Report: "展后第二天 · 跟进事项",
		Samples: []sample{{"客户 A12", "补充产品规格和交付周期，周五前确认。", "待回复"}, {"客户 B03", "同一客户有两条记录，核对后再合并。", "待去重"}},
		trial:   "根据脱敏洽谈笔记列出客户编号、需求、已承诺事项、下一步和截止日期，生成跟进草稿，不要发送。"},
}

func find(sku string) *product {
	for i := range catalog {
		if catalog[i].SKU == sku {
			return &catalog[i]
		}
	}
	return nil
}
