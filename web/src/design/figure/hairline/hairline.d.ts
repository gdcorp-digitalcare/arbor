// Types for the Hairline kernel's helpers (kernel.js, vendored unmodified), as
// its index comment states them. Only what the console's figures call is
// typed; add a helper here when a figure first needs it.

/** A screen point, in the 400 × 320 viewBox. */
export type Pt = [number, number];
/** A world point: x, y on the ground, z up. */
export type World = [number, number, number];
/** A ring sample: its position and its outward normal. */
export interface Sample { u: number; v: number; nu: number; nv: number }
/** A camera. */
export interface Camera { az: number; k: number; S: number; ox: number; oy: number }
/** Projects a world point to the screen. */
export type Projector = (x: number, y: number, z: number) => Pt;
/** Whether a ring sample faces the camera. */
export type Front = (q: Sample) => boolean;
/** A spring: at rest on x; write t to retarget. */
export interface Spring { x: number; v: number; t: number; k: number; c: number; m: number; eps: number }
/** A solid's two paths, as solid() makes them. */
export interface Solid { g: SVGGElement; sil: SVGPathElement; cr: SVGPathElement }
export interface Disposer {
  add(fn: () => void): void;
  on(target: EventTarget, type: string, fn: EventListener, opts?: AddEventListenerOptions | boolean): void;
  dispose(): void;
}
export interface PointerHandlers {
  move(point: Pt, e: PointerEvent): void;
  down?(point: Pt, e: PointerEvent): void;
  leave(e: PointerEvent): void;
}

export interface Hairline {
  Cam(azDeg: number, k: number, S: number): Camera;
  fit(C: Camera, points: World[], cx: number, cy: number): void;
  proj(C: Camera): Projector;
  facing(C: Camera): Front;
  /** The world [x, y] under a screen point, on the plane at height z. */
  unproj(C: Camera, sx: number, sy: number, z: number): [number, number];
  /** [left, right, nearest] samples of a ring on screen. */
  extremes(P: Projector, ring: Sample[]): [Sample, Sample, Sample];
  /** The one cyclic run of samples that pass keep. */
  run(ring: Sample[], keep: (q: Sample) => boolean): Sample[];
  /** One segment between two screen points, as its own subpath. */
  seg(a: Pt, b: Pt): string;
  /** Moves a dot or a circle to a screen point. */
  place(el: Element, point: Pt): void;
  /** A fading mirror under a solid. */
  reflect(svg: SVGSVGElement, parent: Element, P: Projector, front: Front, ring: Sample[], z0: number, depth: number): void;
  /** True when the reader asked for less motion; springs already land at once. */
  reducedMotion(): boolean;
  circ(R: number, n?: number): Sample[];
  rings(x0: number, y0: number, x1: number, y1: number, r: number, b: number): [Sample[], Sample[]];
  prism(P: Projector, front: Front, ring: Sample[], inner: Sample[] | null, z0: number, z1: number): { sil: string; crease: string };
  ringAt(P: Projector, ring: Sample[], z: number): Pt[];
  hull(points: Pt[]): Pt[];
  poly(points: Pt[]): string;
  /** An open polyline string. */
  open(points: Pt[]): string;
  clamp(v: number, a: number, b: number): number;
  lerp(a: number, b: number, t: number): number;
  spring(x: number, opts?: { k?: number; c?: number; m?: number; eps?: number }): Spring;
  stepS(sp: Spring, dt: number): boolean;
  mk<K extends keyof SVGElementTagNameMap>(tag: K, attrs: Record<string, string | number> | null, parent?: Element): SVGElementTagNameMap[K];
  solid(parent: Element): Solid;
  put(solid: Solid, paths: { sil: string; crease: string }): void;
  register(stage: Element, tick: (dt: number, now: number) => boolean): { wake(): void; unregister(): void };
  pointer(stage: HTMLElement, handlers: PointerHandlers): () => void;
  disposer(): Disposer;
  /** Adds the kernel's stylesheet to a document or shadow root, once. */
  inject(root: Document | ShadowRoot): void;
}
