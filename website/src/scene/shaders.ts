import * as THREE from 'three'

/**
 * Custom GLSL Fresnel + Scanline Holographic X-Ray ShaderMaterial.
 * Used when the visitor switches the 3D Showroom to "全息透视 / Holo X-Ray".
 */
export function createHologramMaterial(accentHex = '#38DCFA'): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    uniforms: {
      uTime: { value: 0 },
      uColorA: { value: new THREE.Color(accentHex) },
      uColorB: { value: new THREE.Color('#2563EB') },
      uOpacity: { value: 0.78 },
    },
    vertexShader: /* glsl */ `
      varying vec3 vNormalWorld;
      varying vec3 vViewDir;
      varying vec3 vWorldPos;

      void main() {
        vec4 localPos = vec4(position, 1.0);
        vec3 localNormal = normal;
        #ifdef USE_INSTANCING
          localPos = instanceMatrix * localPos;
          localNormal = mat3(instanceMatrix) * localNormal;
        #endif
        vec4 worldPos = modelMatrix * localPos;
        vWorldPos = worldPos.xyz;
        vNormalWorld = normalize(mat3(modelMatrix) * localNormal);
        vViewDir = normalize(cameraPosition - worldPos.xyz);
        gl_Position = projectionMatrix * viewMatrix * worldPos;
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uTime;
      uniform vec3 uColorA;
      uniform vec3 uColorB;
      uniform float uOpacity;

      varying vec3 vNormalWorld;
      varying vec3 vViewDir;
      varying vec3 vWorldPos;

      void main() {
        float ndotv = abs(dot(normalize(vNormalWorld), normalize(vViewDir)));
        float fresnel = pow(1.0 - clamp(ndotv, 0.0, 1.0), 2.35);

        float scan = 0.5 + 0.5 * sin(vWorldPos.y * 38.0 - uTime * 3.8);
        float fineScan = smoothstep(0.65, 0.98, scan) * 0.35;

        float sweep = smoothstep(0.92, 1.0, sin(vWorldPos.y * 1.4 - uTime * 1.6) * 0.5 + 0.5);

        vec3 baseColor = mix(uColorB, uColorA, fresnel * 0.85 + sweep * 0.45);
        float alpha = clamp((0.10 + fresnel * 0.88 + fineScan + sweep * 0.25) * uOpacity, 0.0, 0.96);

        gl_FragColor = vec4(baseColor * (1.15 + fresnel * 0.85 + sweep * 0.7), alpha);
      }
    `,
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
    side: THREE.DoubleSide,
  })
}

/**
 * Custom GLSL CAD Precision Floor Grid with smooth radial distance attenuation
 * and subtle core energy bounce reflection.
 */
export function createFloorGridMaterial(isLight: boolean): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    uniforms: {
      uTime: { value: 0 },
      uLineColor: { value: new THREE.Color(isLight ? '#2563EB' : '#38DCFA') },
      uSubLineColor: { value: new THREE.Color(isLight ? '#64748B' : '#334155') },
      uGlowColor: { value: new THREE.Color(isLight ? '#3B82F6' : '#0EA5E9') },
      uAlphaScale: { value: isLight ? 0.52 : 0.78 },
    },
    vertexShader: /* glsl */ `
      varying vec3 vWorldPos;
      void main() {
        vec4 wp = modelMatrix * vec4(position, 1.0);
        vWorldPos = wp.xyz;
        gl_Position = projectionMatrix * viewMatrix * wp;
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uTime;
      uniform vec3 uLineColor;
      uniform vec3 uSubLineColor;
      uniform vec3 uGlowColor;
      uniform float uAlphaScale;

      varying vec3 vWorldPos;

      float gridFactor(vec2 coord, float scale, float width) {
        vec2 p = coord / scale;
        vec2 grid = abs(fract(p - 0.5) - 0.5) / fwidth(p);
        float line = min(grid.x, grid.y);
        return 1.0 - min(line / width, 1.0);
      }

      void main() {
        vec2 xz = vWorldPos.xz;
        float dist = length(xz);
        float radialFade = smoothstep(16.5, 2.2, dist);
        if (radialFade <= 0.002) discard;

        float major = gridFactor(xz, 1.6, 1.25);
        float minor = gridFactor(xz, 0.4, 0.9) * 0.35;

        // Concentric radar calibration rings
        float ring1 = smoothstep(0.035, 0.0, abs(dist - 3.35));
        float ring2 = smoothstep(0.03, 0.0, abs(dist - 5.45)) * 0.65;
        float pulseRadius = mod(uTime * 1.45, 9.0);
        float pulseWave = smoothstep(0.45, 0.0, abs(dist - pulseRadius)) * (1.0 - pulseRadius / 9.0) * 0.55;

        // Center soft under-glow under the Nexus Core
        float centerAura = exp(-dist * dist * 0.14) * 0.36;

        vec3 col = mix(uSubLineColor, uLineColor, clamp(major + ring1 + ring2 + pulseWave, 0.0, 1.0));
        col += uGlowColor * (centerAura + pulseWave * 0.7);

        float alpha = clamp((major * 0.34 + minor * 0.22 + ring1 * 0.42 + ring2 * 0.25 + pulseWave * 0.4 + centerAura) * radialFade * uAlphaScale, 0.0, 0.92);
        gl_FragColor = vec4(col, alpha);
      }
    `,
    transparent: true,
    depthWrite: false,
  })
}

/**
 * Custom GLSL soft glowing radial sphere for the central optical chamber aura.
 */
export function createCoreAuraMaterial(): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    uniforms: {
      uTime: { value: 0 },
      uColor: { value: new THREE.Color('#38DCFA') },
      uIntensity: { value: 0.72 },
    },
    vertexShader: /* glsl */ `
      varying vec3 vNormal;
      varying vec3 vViewDir;
      void main() {
        vec4 wp = modelMatrix * vec4(position, 1.0);
        vNormal = normalize(mat3(modelMatrix) * normal);
        vViewDir = normalize(cameraPosition - wp.xyz);
        gl_Position = projectionMatrix * viewMatrix * wp;
      }
    `,
    fragmentShader: /* glsl */ `
      uniform float uTime;
      uniform vec3 uColor;
      uniform float uIntensity;
      varying vec3 vNormal;
      varying vec3 vViewDir;

      void main() {
        float ndv = clamp(dot(normalize(vNormal), normalize(vViewDir)), 0.0, 1.0);
        float core = pow(ndv, 2.2);
        float breath = 0.85 + 0.15 * sin(uTime * 2.1);
        float alpha = core * 0.42 * breath * uIntensity;
        gl_FragColor = vec4(uColor * (1.2 + core * 0.8), alpha);
      }
    `,
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
  })
}

/**
 * Custom GLSL circular soft-dot particle shader (eliminates blocky WebGL point sprites).
 */
export function createParticleMaterial(isLight: boolean): THREE.ShaderMaterial {
  return new THREE.ShaderMaterial({
    uniforms: {
      uTime: { value: 0 },
      uColorA: { value: new THREE.Color(isLight ? '#2563EB' : '#38DCFA') },
      uColorB: { value: new THREE.Color(isLight ? '#0EA5E9' : '#60A5FA') },
      uOpacity: { value: isLight ? 0.55 : 0.75 },
    },
    vertexShader: /* glsl */ `
      attribute float aScale;
      attribute float aPhase;
      uniform float uTime;
      varying float vMix;
      varying float vAlpha;

      void main() {
        vec3 p = position;
        p.y += sin(uTime * 0.6 + aPhase) * 0.18;
        p.x += cos(uTime * 0.4 + aPhase * 1.3) * 0.12;
        vec4 mv = modelViewMatrix * vec4(p, 1.0);
        gl_Position = projectionMatrix * mv;
        gl_PointSize = clamp(aScale * (180.0 / max(-mv.z, 1.0)), 2.0, 14.0);
        vMix = 0.5 + 0.5 * sin(aPhase + uTime * 0.8);
        vAlpha = 0.45 + 0.55 * sin(aPhase * 2.1 + uTime * 1.3);
      }
    `,
    fragmentShader: /* glsl */ `
      uniform vec3 uColorA;
      uniform vec3 uColorB;
      uniform float uOpacity;
      varying float vMix;
      varying float vAlpha;

      void main() {
        float d = length(gl_PointCoord - vec2(0.5));
        if (d > 0.5) discard;
        float glow = smoothstep(0.5, 0.05, d);
        vec3 col = mix(uColorA, uColorB, vMix);
        gl_FragColor = vec4(col, glow * glow * vAlpha * uOpacity);
      }
    `,
    transparent: true,
    depthWrite: false,
    blending: THREE.AdditiveBlending,
  })
}
