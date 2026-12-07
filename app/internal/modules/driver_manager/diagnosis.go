package drivermgr

import "fmt"

// ProblemDiagnosis 描述 Windows 设备管理器错误码的语义说明与建议修复路径。
type ProblemDiagnosis struct {
	Code       uint32 `json:"code"`
	Severity   string `json:"severity"` // error | warning | info
	TitleKey   string `json:"titleKey"`
	AdviceKey  string `json:"adviceKey"`
	CanEnable  bool   `json:"canEnable,omitempty"`
	CanRollbk  bool   `json:"canRollback,omitempty"`
	CanRescan  bool   `json:"canRescan,omitempty"`
}

// DiagnoseProblemCode 将 CM_PROB_* 设备问题码映射为结构化诊断建议与 i18n 键。
func DiagnoseProblemCode(code uint32) ProblemDiagnosis {
	switch code {
	case 1:
		return ProblemDiagnosis{Code: code, Severity: "warning", TitleKey: "t_driver_prob_code_1", AdviceKey: "t_driver_prob_advice_reinstall", CanRescan: true, CanRollbk: true}
	case 10:
		return ProblemDiagnosis{Code: code, Severity: "error", TitleKey: "t_driver_prob_code_10", AdviceKey: "t_driver_prob_advice_rollback", CanRollbk: true, CanRescan: true}
	case 12:
		return ProblemDiagnosis{Code: code, Severity: "error", TitleKey: "t_driver_prob_code_12", AdviceKey: "t_driver_prob_advice_resource", CanRescan: true}
	case 14:
		return ProblemDiagnosis{Code: code, Severity: "info", TitleKey: "t_driver_prob_code_14", AdviceKey: "t_driver_prob_advice_reboot"}
	case 18, 28:
		return ProblemDiagnosis{Code: code, Severity: "warning", TitleKey: "t_driver_prob_code_28", AdviceKey: "t_driver_prob_advice_update", CanRescan: true}
	case 22:
		return ProblemDiagnosis{Code: code, Severity: "info", TitleKey: "t_driver_prob_code_22", AdviceKey: "t_driver_prob_advice_enable", CanEnable: true}
	case 31, 32, 37, 39:
		return ProblemDiagnosis{Code: code, Severity: "error", TitleKey: "t_driver_prob_code_31", AdviceKey: "t_driver_prob_advice_rollback", CanRollbk: true, CanRescan: true}
	case 43:
		return ProblemDiagnosis{Code: code, Severity: "error", TitleKey: "t_driver_prob_code_43", AdviceKey: "t_driver_prob_advice_code43", CanRollbk: true, CanRescan: true}
	case 45:
		return ProblemDiagnosis{Code: code, Severity: "info", TitleKey: "t_driver_prob_code_45", AdviceKey: "t_driver_prob_advice_reconnect", CanRescan: true}
	case 52:
		return ProblemDiagnosis{Code: code, Severity: "error", TitleKey: "t_driver_prob_code_52", AdviceKey: "t_driver_prob_advice_signature", CanRollbk: true}
	default:
		return ProblemDiagnosis{
			Code:      code,
			Severity:  "warning",
			TitleKey:  "t_driver_prob_code_generic",
			AdviceKey: "t_driver_prob_advice_generic",
			CanRescan: true,
			CanRollbk: true,
		}
	}
}

// FormatProblemCode 返回标准的 "Code N" 展示标签。
func FormatProblemCode(code uint32) string {
	return fmt.Sprintf("Code %d", code)
}
