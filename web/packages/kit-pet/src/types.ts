export type Reaction = 'wave' | 'think' | 'celebrate' | 'hide' | 'rest' | 'sleep'
export type Pose = Reaction | 'idle' | 'jump' | 'run' | 'walk' | 'drag' | 'land' | 'lookUp' | 'crouch'
export interface Point { x: number; y: number }
export interface FoxFlight { upright: number; dive: number; brace: number }
export interface TrailPoint extends Point { angle: number; length: number; thickness: number; opacity: number }
