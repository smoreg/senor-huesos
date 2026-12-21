// SPDX-License-Identifier: MIT OR Apache-2.0
// Differential-test oracle: poses a skeleton JSON file with Rigby2D's own core and prints world
// bone matrices, slot state and world vertices.
//
// node oracle.mjs <rigby2d checkout> <skeleton.json> <fps> [maxFrames]
// Prints JSON: { anims: { "<name>": [ { t, world, order, att, color, verts } ] } }, where "" is
// the setup pose.
import { readFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';

const [rigby, file, fpsArg, maxArg] = process.argv.slice(2);
const core = (m) => import(pathToFileURL(join(rigby, 'src/core', m)).href);
const { readSkeletonJson } = await core('interop.js');
const { Pose } = await core('pose.js');

const { skeleton: sk } = readSkeletonJson(JSON.parse(readFileSync(file, 'utf8')));
const fps = Number(fpsArg || 30);
const maxFrames = Number(maxArg || 1000);

function dump(pose, t) {
  return {
    t,
    world: pose.world.map((m) => [m.a, m.b, m.c, m.d, m.tx, m.ty]),
    order: pose.drawOrder.slice(),
    att: pose.attachment.map((a) => a ?? ''),
    color: pose.color.map((c) => c.slice()),
    verts: pose.quads(sk).map((q) => ({ slot: q.slot, name: q.attachment.name, p: q.positions.flat() })),
  };
}

const out = { anims: {} };
const setup = new Pose(sk);
out.anims[''] = [dump(setup, 0)];
for (const anim of sk.animations) {
  const frames = [];
  const n = Math.min(maxFrames, Math.ceil(anim.duration * fps + 1e-9));
  const pose = new Pose(sk);
  for (let f = 0; f <= n; f++) {
    const t = Math.min(f / fps, anim.duration);
    pose.reset(sk);
    pose.apply(sk, anim, t, 1);
    pose.updateWorld(sk);
    frames.push(dump(pose, t));
  }
  out.anims[anim.name] = frames;
}
process.stdout.write(JSON.stringify(out));
