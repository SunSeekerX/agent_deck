package uikit

import (
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"
)

// Static, zero-idle Kage shaders for terminal post-processing (no Time uniform or animation loop).
const retroCRTShaderSrc = `package main

func ColorEffect(pos vec2, color vec4) vec4 {
	sz := max(rectSize(), vec2(1.0, 1.0))
	uv := pos / sz
	scan := 1.0 - 0.055*(0.5+0.5*sin(pos.y*2.0943951))
	d := (uv - vec2(0.5, 0.5)) * 2.0
	vig := 1.0 - 0.14*clamp(dot(d, d)*0.5, 0.0, 1.0)
	shade := scan * vig
	rgb := clamp(color.rgb*shade, vec3(0.0), vec3(color.a))
	return vec4(rgb, color.a)
}
`

const softGlowShaderSrc = `package main

func LayerEffect(pos vec2) vec4 {
	base := layerAt(pos)
	off := 1.25
	n0 := layerSample(pos + vec2(off, 0.0))
	n1 := layerSample(pos + vec2(-off, 0.0))
	n2 := layerSample(pos + vec2(0.0, off))
	n3 := layerSample(pos + vec2(0.0, -off))
	avg := (n0 + n1 + n2 + n3) * 0.25
	luma := dot(avg.rgb, vec3(0.299, 0.587, 0.114))
	bloomMask := smoothstep(0.32, 0.92, luma)
	warmHalo := avg.rgb * vec3(1.03, 0.99, 0.93) * (0.16 * bloomMask)
	rgb := clamp(base.rgb+warmHalo, vec3(0.0), vec3(base.a))
	return vec4(rgb, base.a)
}
`

var (
	retroCRTOnce   sync.Once
	retroCRTShader *shader.Shader

	softGlowOnce   sync.Once
	softGlowShader *shader.Shader
)

func compileRetroCRT() *shader.Shader {
	retroCRTOnce.Do(func() {
		if s, err := shader.Compile(retroCRTShaderSrc); err == nil {
			retroCRTShader = s
		}
	})
	return retroCRTShader
}

func compileSoftGlow() *shader.Shader {
	softGlowOnce.Do(func() {
		if s, err := shader.Compile(softGlowShaderSrc); err == nil {
			softGlowShader = s
		}
	})
	return softGlowShader
}

// TerminalShaderEffect returns a lazily compiled MyGo ui.Effect for the given terminal shader preset
// ("retro_crt" or "soft_glow"). Unknown presets, "none", or shader compilation failures safely degrade to nil.
func TerminalShaderEffect(preset string) ui.ElementEffect {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "retro_crt":
		s := compileRetroCRT()
		if s == nil {
			return nil
		}
		return s.Effect(shader.Options{})
	case "soft_glow":
		s := compileSoftGlow()
		if s == nil {
			return nil
		}
		return s.Effect(shader.Options{})
	default:
		return nil
	}
}
