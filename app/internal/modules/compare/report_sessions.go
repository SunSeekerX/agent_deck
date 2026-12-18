package compare

import "fmt"

func GenerateMergePlanReport(plan *FolderMergeResult, opts ReportOptions) string {
	if plan == nil {
		return ""
	}
	rows := make([]StructuredRow, 0, len(plan.Entries))
	for _, e := range plan.Entries {
		a, b := "", ""
		if e.Left != nil {
			a = e.Left.RelPath
		}
		if e.Right != nil {
			b = e.Right.RelPath
		}
		rows = append(rows, StructuredRow{Group: e.RelPath, Key: string(e.Resolution), Left: a, Right: b, Status: e.Status})
	}
	return GenerateStructuredReport(finalizeStructuredResult(SessionFolderMerge, plan.LeftLabel, plan.RightLabel, rows), opts)
}

func GeneratePictureReport(res *PictureCompareResult, opts ReportOptions) string {
	if res == nil {
		return ""
	}
	s := res.Stats
	rows := []StructuredRow{
		makeStructRow("Image", "Size", fmt.Sprintf("%dx%d", s.LeftWidth, s.LeftHeight), fmt.Sprintf("%dx%d", s.RightWidth, s.RightHeight), false),
		makeStructRow("Image", "Format", s.LeftFormat, s.RightFormat, false),
		makeStructRow("Pixels", "Diff", "0", fmt.Sprint(s.DiffPixels), false),
		makeStructRow("Pixels", "Max delta", "0", fmt.Sprint(s.MaxDelta), false),
		makeStructRow("Pixels", "PSNR", "999", fmt.Sprint(s.PSNR), false),
		makeStructRow("Pixels", "Diff %", "0", fmt.Sprint(s.DiffPercent), false)}
	return GenerateStructuredReport(finalizeStructuredResult(SessionPicture, opts.LeftLabel, opts.RightLabel, rows), opts)
}
func GeneratePatchReport(files []PatchFileEntry, raw string, opts ReportOptions) string {
	if opts.Format == ReportPatch {
		return raw
	}
	var rows []StructuredRow
	for _, f := range files {
		for _, h := range f.Hunks {
			for _, ln := range h.Lines {
				r := StructuredRow{Group: f.OldPath + " → " + f.NewPath, Key: fmt.Sprintf("%d / %d", ln.OldNum, ln.NewNum), Left: ln.Text, Right: ln.Text, Status: StatusSame}
				if ln.Kind == '+' {
					r.Left = ""
					r.Status = StatusRightOnly
				} else if ln.Kind == '-' {
					r.Right = ""
					r.Status = StatusLeftOnly
				}
				rows = append(rows, r)
			}
		}
	}
	return GenerateStructuredReport(finalizeStructuredResult(SessionPatch, opts.LeftLabel, opts.RightLabel, rows), opts)
}
