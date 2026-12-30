#version 300 es
precision highp float;

uniform sampler2D surface;
uniform vec2 viewport;
uniform vec4 button; // centre and half-size, in CSS pixels
uniform float dark;
uniform float progress;
uniform float radius;
in vec2 uv;
out vec4 color;

// Compact bell: outside the lens the actual page stays sharp and live.
float bell(float x) { return exp2(-x * x); }

void main() {
  vec2 p = uv * viewport;
  vec2 delta = p - button.xy;
  float dist = length(delta);
  vec2 normal = delta / max(1.0, dist);
  float span = clamp(min(viewport.x, viewport.y) * .122, 65.0, 116.0);
  float launch = smoothstep(.09, .22, progress);
  float pull = smoothstep(0., .13, progress) * (1. - smoothstep(.13, .345, progress));
  float release = 1. - smoothstep(.69, 1., progress);

  // The wave rolls a little unevenly around the control, not as a rigid disc.
  float swell = sin(dot(normal, vec2(5., 3.)) + progress * 5.);
  float ripple = cos(dot(normal, vec2(-8., 4.)) - progress * 6.);
  float z = (dist - radius) / span + launch * (.058 * swell + .025 * ripple);
  vec2 edge = min(p, viewport - p);
  float rim = exp2(-min(edge.x, edge.y) / 11.) * smoothstep(-.1, .65, -z) * release;
  float drawIn = pull * bell(dist / (span * 2.35));
  float wave = launch * (1. - smoothstep(1.05, 2.05, abs(z + .23)));
  if (max(max(wave, drawIn), rim) < .002) {
    color = vec4(0.);
    return;
  }

  // A compressed leading edge, then a reverse displacement as it relaxes.
  float crest = bell(z * 1.65);
  float wake = bell((z + .8) * 1.85);
  float bend = -.265 * sin(z * 2.78 + .71) * bell(z * 1.36) + .045 * wake;
  float shift = span * (bend * wave + .15 * drawIn);
  vec2 sampleAt = uv + normal * shift / viewport;
  vec2 split = normal * (1.6 * crest * wave) / viewport;
  // Mip levels give a continuous soft focus at the crest without a full-page blur.
  float density = float(textureSize(surface, 0).x) / viewport.x;
  float level = log2(1. + density * wave * crest * crest * mix(2.8, 5., dark));
  vec3 page = textureLod(surface, sampleAt, level).rgb;
  page.r = textureLod(surface, sampleAt + split, level).r;
  page.b = textureLod(surface, sampleAt - split, level).b;

  // Cobalt and violet in the wake, ice-blue along the ridge. The colour
  // lingers briefly on the part of the window edge the wave has reached.
  vec3 cold = mix(vec3(.08,.48,1.), vec3(.48,.28,1.), .5 + .5 * swell);
  vec3 ice = mix(vec3(.03,.77,1.), vec3(.24,1.,.88), .5 + .5 * ripple);
  vec3 tint = mix(cold, ice, smoothstep(-.55, .45, z));
  float gleam = bell((z - .08) * 3.7);
  float caustic = bell((z - .29) * 15.);
  float light = wave * (.4 * crest + .17 * wake + .10 * gleam) + rim * .64;
  vec3 lit = mix(page, tint, light * mix(.66, 1., dark));
  lit += wave * (gleam * .19 + caustic * .08) * mix(.24, 1., dark);

  // Tiny glints follow the trailing surface rather than moving with the page.
  vec2 grid = (p - normal * progress * 48.) / 52.;
  vec2 seed = fract(sin(mat2(25.1,91.7,17.3,39.2) * floor(grid)) * 1583.5);
  float speck = 1. - smoothstep(.25, 1.35, length(fract(grid) - .1 - .8 * seed) * 52.);
  lit = mix(lit, vec3(dark), speck * wake * wave * .8);

  // Leave the button in front of the outgoing lens.
  vec2 q = abs(delta) - max(button.zw - button.w, vec2(0.));
  float outside = smoothstep(0., 14., length(max(q, 0.)) - button.w);
  float alpha = outside * max(max(wave, smoothstep(0., .16, drawIn)), min(1., rim * 3.));
  color = vec4(lit * alpha, alpha);
}
