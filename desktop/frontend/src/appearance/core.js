import { glyphs } from "./glyphs.js";
import {
  WebGLRenderer,
  Scene,
  OrthographicCamera,
  BufferGeometry,
  Float32BufferAttribute,
  ShaderMaterial,
  Points,
  NormalBlending,
} from "three";
const common = `attribute vec3 destiny, glyph, previousGlyph;
uniform float formation, change, progress, gather;
uniform float t, night, ratio, opening, density, rate, follow, clock;uniform vec2 mouse,shift;uniform vec3 tint;varying vec3 hue;varying float opacity;
mat2 rot(float r){return mat2(cos(r),sin(r),-sin(r),cos(r));}
void finishPoint(vec3 p){
 if(follow>.5){
   vec2 delta=p.xy-mouse;
   float strength=1.-smoothstep(.56,.70,length(mouse));
   p.xy+=strength*(exp(-dot(delta,delta)*9.)*delta*.47+.023*mouse*exp(-dot(mouse,mouse)));
 }
 float u=destiny.x,v=destiny.y,kind=destiny.z,seed=position.z;
 float delay=.14*seed+.15*step(2.5,kind)+.08*fract(abs(u));
 float k=smoothstep(delay,.61+delay,opening);
 vec2 home=p.xy*146.,dest;float alpha=1.,size=1.,h=.5+.5*sin(6.28*u+clock*.5);
 float angle=6.2831853*u;float flow=clock*.42;float pi=3.14159265;
 if(kind<.5){
  dest=vec2(-436.,235.)+p.xy*104.;size=.88;
 }else if(kind<1.5){
  float z=angle+.085*sin(flow+angle*3.)+.026*v;float w=sin(3.*z+flow+v*1.1);
  float soft=.4+.6*pow(abs(cos(z)),3.);
  float rad=1.+(.043*w+.044*v+.018*sin(z*4.-flow))*soft;
  dest=vec2(664.*sign(cos(z))*pow(abs(cos(z)),.74),402.*sign(sin(z))*pow(abs(sin(z)),.74))*rad+vec2(5.*v,11.*cos(z+flow*.65)+12.*sin(z*2.));
  alpha=.14+.69*pow(abs(sin(2.*z+flow*.48)),3.);size=.63+.35*seed;
 }else if(kind<2.5){
  float z=angle+flow*.35;float R=112.+8.*v+3.*sin(3.*z+flow);
  dest=vec2(-436.,235.)+rot(-.52)*vec2(cos(z)*R,sin(z)*R*.86);alpha=.28+.53*h;size=.76;
 }else if(kind<3.5){
  dest=vec2(-275.+v*1.4+1.1*sin(u*12.+flow),-291.+u*582.);alpha=.6*sin(3.14159*u);size=.7;
 }else{
  dest=destiny.xy;alpha=kind<4.5?.45:1.14;size=kind<4.5?.7:.91;
 }
 vec2 pos=mix(home+shift,dest,k);float bend=4.*k*(1.-k);
 pos+=bend*(vec2(-home.y,home.x)*.7+vec2(cos(position.x),sin(position.x))*seed*42.+vec2(0.,sin(u*6.+seed)*44.));

 vec3 ink=mix(vec3(.034,.093,.105),vec3(.73,.82,.81),night);
 vec3 shell=mix(vec3(.16,.265,.26),vec3(.95,.88,.74),night);
 hue=mix(ink,shell,h*.72);
 if(tint.r>=0.){float lum=dot(tint,vec3(.2126,.7152,.0722));vec3 base=mix(tint*min(1.,.51/max(lum,.01)),mix(tint,vec3(1.),clamp((.62-lum)/max(.01,1.-lum),0.,1.)),night);hue=mix(base*(.73+.26*h),vec3(1.),.1*h);}hue=mix(hue,vec3(.94,.97,.93),.06*seed+.48*pow(seed,24.));
 float amount=step(fract(position.x*.1531),density);
 opacity=mix(min(.97,opacity*1.57+.14)*amount,min(1.,alpha*(.52+opacity))*(kind<.5?amount:1.),k);
 if(formation>0.){
   float spread=smoothstep(0.,1.,formation);
   // Stagger departures and shorten the final flights. The last rank lands
   // exactly when the last digit settles, before the right-hand reunion.
   float rank=glyph.z;
   float launch=.085*min(rank/.19,1.)+.75*clamp((rank-.19)/.51,0.,1.);
   float arrival=launch+.125;
   if(rank>.70){
     float remaining=(1.-rank)/.30;
     float tail=remaining*remaining;
     launch=.986-.151*tail;
     arrival=1.-.04*tail;
   }
   float flight=smoothstep(launch,arrival,progress);
   float arc=sin(pi*flight);
   float theta=6.2831853*seed+clock*.19;
   vec2 source=vec2(-174.,0.)+home*(1.-.32*progress);
   vec2 target=mix(previousGlyph.xy,glyph.xy,smoothstep(.12*seed,.64+.18*seed,change));
   float stroke=1.-step(.43,rank);
   // The outer layers of the orb wrap around the number, leaving its strokes clear.
   vec2 shellPoint=vec2(174.,47.)+vec2(158.,78.)*vec2(cos(theta),sin(theta))
      *(1.+.14*sin(position.x*3.1+clock*.46)+.06*sin(3.*theta+clock*.38));
   target=mix(shellPoint,target+.68*vec2(sin(theta*3.),cos(theta*2.)),stroke);
   vec2 path=mix(source,target,flight);
   path.y+=arc*(22.*sin(6.28*flight+clock*.42)+17.*sin(position.x*7.+clock*.65));
   float reunion=smoothstep(.16*seed,.82+.18*seed,gather);
   path=mix(path,vec2(174.,24.)+home,reunion);
   path+=sin(pi*reunion)*vec2(-home.y,home.x)*.42;
   pos=mix(pos,path,spread);
   float effect=spread*(1.-reunion);
   float landed=smoothstep(.71,1.,flight);
   float intensity=mix(.19+.35*seed,.76+.23*seed,stroke);
   opacity=mix(opacity,mix(.46+.34*seed,intensity,landed),effect*smoothstep(0.,.14,flight));
   gl_PointSize=mix(gl_PointSize,ratio*(1.05+.74*seed+.48*stroke*landed),effect*smoothstep(0.,.4,flight));
   hue=mix(hue,tint.r<0.?ink:hue,.73*stroke*landed*effect);
 }
 gl_PointSize*=mix(1.09,size,k);gl_Position=vec4(pos/vec2(726.,450.),p.z*.15,1.);}`;
const particle =
  common +
  `void main(){float a=position.x+t*.108,b=position.y,k=position.z;float d=1.+.086*sin(3.*a+t*.64+sin(b*3.))*sin(b)+.077*cos(5.*b-2.*a+t*.49);float lat=b+.095*sin(3.*a+t*.63)*sin(b)+.1*sin(4.*b+t*.72);vec3 p=vec3(cos(a)*sin(lat),cos(lat),sin(a)*sin(lat))*d;
p.xz=rot(.33*sin(t*.26))*p.xz;p.yz=rot(.37*sin(t*.29)+.23)*p.yz;p.xy=rot(.43+.13*cos(.26*t))*p.xy;
p*=.67*(.97+.025*sin(t*1.55)+.068*k*k);float rim=smoothstep(.3,.73,length(p.xy));float q=.5+.5*sin(b*12.+sin(a*2.+t*.24)*1.4-t*.6);float glow=.5+.5*sin(t*1.65+43.*k);
opacity=(.16+.51*q+.21*rim)*(.74+.25*p.z+.23*glow);gl_PointSize=ratio*(.95+1.13*k+.44*q+pow(k,36.)*2.7*glow);finishPoint(p);}`;
export function core(canvas, dark) {
  const r = new WebGLRenderer({
      canvas,
      alpha: true,
      powerPreference: "low-power",
    }),
    scene = new Scene(),
    cam = new OrthographicCamera(-1, 1, 1, -1, 0, 3),
    geo = new BufferGeometry(),
    arr = [],
    dest = [],
    dpr = Math.min(devicePixelRatio, 1.5);
  cam.position.z = 1;
  r.setSize(1452 * dpr, 900 * dpr, false);
  let seed = 109;
  const rand = () => (seed = (seed * 16807) % 2147483647) / 2147483647;
  for (let i = 0; i < 5900; i++)
    arr.push(i * 2.39996323, Math.acos(1 - (2 * (i + 0.5)) / 5900), rand());
  for (let i = 0; i < 5900; i++) {
    const j = (i * 3011) % 5900;
    let kind = [1850, 3690, 4170, 5900].findIndex((limit) => j < limit);
    dest.push(rand(), rand() * 2 - 1, kind);
  }
  geo.setAttribute("position", new Float32BufferAttribute(arr, 3));
  geo.setAttribute("destiny", new Float32BufferAttribute(dest, 3));
  const glyph = new Float32BufferAttribute(new Float32Array(5900 * 3), 3);
  const previous = glyph.clone();
  geo.setAttribute("glyph", glyph);
  geo.setAttribute("previousGlyph", previous);
  const u = {};
  for (let [key, value] of Object.entries({
    formation: 0,
    progress: 0,
    gather: 0,
    change: 1,
    t: 0,
    night: +dark,
    ratio: dpr,
    shift: [0, 0],
    tint: [-1, 0, 0],
    mouse: [3, 3],
    opening: 0,
    density: 1,
    rate: 0.3,
    follow: 1,
    clock: 0,
  }))
    u[key] = { value };
  const material = new ShaderMaterial({
    vertexShader: particle,
    fragmentShader: `varying vec3 hue;varying float opacity;void main(){gl_FragColor=vec4(hue,opacity*(1.-smoothstep(.25,.5,length(gl_PointCoord-.5))));}`,
    uniforms: u,
    transparent: true,
    blending: NormalBlending,
    depthWrite: false,
    depthTest: false,
  });
  const points = new Points(geo, material);
  points.frustumCulled = false;
  scene.add(points);
  const pointsAttr = geo.getAttribute("destiny");
  return {
    inscription(percent, first) {
      previous.array.set(glyph.array);
      const pixels = glyphs(percent, Math.ceil(5900 * 0.43));
      for (let i = 0; i < 5900; i++) {
        const [x, y] = pixels[i] ?? [0, 0];
        glyph.setXYZ((i * 3011) % 5900, x, y, i / (glyph.count - 1));
      }
      if (first) previous.array.set(glyph.array);
      glyph.needsUpdate = previous.needsUpdate = true;
    },
    layout(controls) {
      let candidates = [];
      for (const { x, y, value, type } of controls) {
        if (type === "range") {
          for (let j = 0; j < 228; j++) {
            let u = j / 227;
            candidates.push([
              x - 82 + 164 * u,
              y + 0.55 * Math.sin(j * 23),
              u < value ? 5 : 4,
            ]);
          }
          for (let j = 0; j < 76; j++) {
            let a = j * 2.4;
            candidates.push([
              x - 82 + 164 * value + Math.cos(a) * 5,
              y + Math.sin(a) * 5,
              5,
            ]);
          }
        } else {
          for (let j = 0; j < 126; j++) {
            let a = j * 0.05;
            candidates.push([
              x + Math.sign(Math.cos(a)) * 11 + 9 * Math.cos(a),
              y + 9 * Math.sin(a),
              value ? 5 : 4,
            ]);
            if (j < 40)
              candidates.push([
                x - 11 + j * 0.56,
                y + 9 * (j % 2 ? 1 : -1),
                value ? 5 : 4,
              ]);
          }
          for (let j = 0; j < 86; j++) {
            let a = j * 2.4,
              r = 6 * Math.sqrt(j / 86);
            candidates.push([
              x + (value ? 11 : -11) + r * Math.cos(a),
              y + r * Math.sin(a),
              5,
            ]);
          }
        }
      }
      let cursor = 0;
      for (let i = 0; i < 5900; i++) {
        const j = (i * 3011) % 5900;
        if (j < 4170) continue;
        let target = candidates[cursor++];
        if (target) pointsAttr.setXYZ(i, ...target);
        else pointsAttr.setXYZ(i, dest[i * 3], dest[i * 3 + 1], 3);
      }
      pointsAttr.needsUpdate = true;
    },
    theme(v) {
      u.night.value = +v;
    },
    draw(params) {
      for (const key in params) u[key].value = params[key];
      r.render(scene, cam);
    },
  };
}
