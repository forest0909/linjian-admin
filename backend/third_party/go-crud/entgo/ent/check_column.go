package ent

// 本文件手写，不是 ent 生成物，重新生成时不会被覆盖。

// CheckColumn 是 checkColumn 的导出包装，供 ent 之外的包（如 filter/field/sorting
// 处理器）在构造查询片段前校验字段是否为当前表的真实列，从而拒绝跨列访问。
func CheckColumn(t, c string) error {
	return checkColumn(t, c)
}
