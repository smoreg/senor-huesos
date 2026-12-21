# Señor Huesos

A 2D cut-out animator for AI agents. The agent names bones and key poses; huesos moves the
pictures and answers with two things: what the figure looks like now, and what is wrong with it.

![The example robot walking](docs/walk.gif)

There is no window and no editor. It is one program, `huesos`, used from the shell or over MCP,
and the whole rig is a folder of plain files. (*Señor Huesos* is Spanish for Mr. Bones. Russian
speakers: yes, we know.)

Why not drive an ordinary animation editor? An agent cannot watch a timeline. It needs a picture
it can afford to look at, numbers for what the picture does not show (a foot that slides by three
pixels, a seam that opens on frame 12), and a way to say "put the wrist here" instead of guessing
angles. Those three are what huesos is made of.

## Install

Go 1.25 or newer:

```sh
go install github.com/smoreg/senor-huesos/cmd/huesos@latest
```

For Claude Code, with the folder your rigs live in (it has to exist):

```sh
mkdir -p ~/rigs
claude mcp add huesos -- huesos mcp --root ~/rigs
```

Any other MCP client starts `huesos mcp --root FOLDER` on stdio. The server reads and writes
nothing outside that folder, wherever the links in it lead.

## Try it

The repository has a robot drawn by code: eleven part pictures, a list of ops that rigs it and a
list that makes it walk. Run this in a clone of the repository:

```sh
go install ./cmd/huesos
go run ./examples/robot demo
cd demo
huesos new project=robot canvas=600,800 root=300,740
huesos edit project=robot ops_file=rig.json
huesos edit project=robot ops_file=walk.json
huesos render project=robot anim=walk frames=0,2,4,6 overlays=bones
huesos export project=robot target=strip
huesos export project=robot target=godot_scene res=res://robot
```

Every command answers with JSON and names the pictures it wrote: in a new temporary folder, or in
the one `--out` names. Over MCP the pictures come in the answer itself. The `render` above gives
this:

![Four frames of the walk with the bones drawn over](docs/bones.png)

Now ask for a step that is too long, without saving it:

```sh
huesos edit project=robot dry_run=true ops='[{"op": "pose", "anim": "walk", "frame": 6, "bones": {"foot_near": {"at": [250, 699]}}}]'
```

The answer says what the picture would barely show:

```json
{
  "check": "reach",
  "level": "warning",
  "anim": "walk",
  "frames": "6",
  "where": "leg_near",
  "message": "the target is up to 4 px out of reach (chain 233 px)",
  "at": [250, 699]
}
```

## Commands

The same seven over MCP and in the shell. `huesos help COMMAND` lists the fields.

| Command | What it does |
| --- | --- |
| `new` | makes a project: empty, from a skeleton JSON, or from a kit of parts with their joints |
| `info` | tells what is in a project; `what=ops` explains the ops |
| `edit` | applies a list of ops as one step: all of them or none. Answers with the checks and a picture, before and after |
| `render` | draws a pose, frames, the whole clip, a joint swept through its angles, or the parts; with bones, mesh or weights over it; with the way of a hand or a blade over the clip (`trail:<bone>`); beside a reference, or against an earlier step |
| `check` | looks for problems, worst first, with close-ups if asked |
| `export` | writes what a game takes |
| `history` | lists the steps, undoes, redoes, goes back to any of them |

Points are canvas pixels with Y down, as the parts were drawn. Angles are degrees on the screen,
counter-clockwise from the right.

## Ops

| For | Ops |
| --- | --- |
| Bones | `add_bone` `set_bone` `joint` `delete_bone` `ik` `delete_ik` `rename` |
| Parts | `add_part` `set_part` `delete_part` `mesh` `weights` `draw_order` |
| Keys | `anim` `pose` `copy_pose` `delete_keys` `curve` `draw_order_key` `event` |
| Motion | `smooth` `stagger` `spring` `plant` `settle` `retime` |
| Drawings to match | `ref` `fit` |
| What must hold | `clip` `feet` `grip` `limit` `ground` `allow` |

A few that save the most work:

- `pose` takes a bone by its angle, by the point its tip should aim at, or by where the wrist
  should go (`reach`): the arm bends by itself, and if the point is too far the answer says by how
  much.
- `add_part` with `weights` makes a mesh that bends across the joints. No vertices to place by hand.
- `fit` turns the bones until the figure matches a drawing of the pose. Pose it roughly first. It
  tells how far the outline is off and how much of the two silhouettes overlaps (IoU); `check`
  with `reference` counts the same overlap. Give both the same `hidden`: the slots the drawing
  does not have.
- `spring` lets hair, straps and antennas swing after the motion.
- `limit` says once how far an elbow or a wrist may turn, `ground` where the ground is. From then
  on every edit tells which frame wrings the wrist or drives the sword into the floor, and `reach`
  bends the elbow the way it goes.
- `plant` keeps a knee where it kneels: pose the body freely, and the pelvis gives way. `settle`
  lays the whole figure on the ground line on every frame: turn the root for a fall or a roll, and
  whatever shows lowest touches the ground. Given `from_frame` and `to_frame`, both leave the other
  frames as they are.

## Checks

| Check | Finds |
| --- | --- |
| `structure` | missing pictures, names that lead nowhere, bones thrown out of all bounds |
| `mesh` | slivers, vertices off the picture, folded triangles (a fold too small to see is info), a boot that turns with the shin while the foot stands |
| `reach` | IK targets the limb cannot reach |
| `jumps` | a bone that turns too far in one frame or pops for a single one, a knee that flips |
| `contract` | a clip that is not what the game asked for: its length, its events, frames that stand still after the last key, a loop that does not close, a figure cut by its cell |
| `gaps` | background between two parts drawn to meet: a joint that opens, a part moved off its joint, cloth that tears, a hole; with the frame, the place and the width. Notches in the outline, like an armpit under a raised arm, are only counted. A part moved off its joint where no gap opens or only the outline is notched, like an arm in the middle of the body, a head sunk behind it or a picture drawn out into a thread, is info: from 2% of the figure's size on, and below the part's own thickness there only when a part behind shows in between. A part is held by the nearest bone above with a picture it touches in the setup pose: a collar bone without one between an arm and the body is passed over, and so is a neck with a necklace only. But a part that starts farther from such a bone's start than it is large floats, like a hand at the end of a bare arm, and may go anywhere. A flat picture on the root that goes down to the ground (the `ground` line, else the height of the root) does not hold a figure that goes down to the ground too: a leg that starts above grass and ends deep in it, and, where the picture goes below the ground like a shadow, what starts above it, soles at the line and a foot anywhere on it. What ends higher is held, like a lid on its box or a chest on a coiled tail, and so is a wheel that ends below its cart, by more than 12% of the cart's height and 2% of the figure's. With the root lower than the soles, under a platform or where `new` puts it, at the bottom of the canvas, a shadow or that platform may be taken for a part of the figure: set the `ground` line at the soles. A raft or a fish with the root in its middle looks like a shadow, a coiled tail that a chest or a staff goes half-way into like grass, and a mat or grass that ends above the soles of a one-piece figure like a cart: give it a bone of its own. Nor does the root hold a foot that a shin ends at. Parts that only hang side by side, like the torso and the thighs of a hip without a picture, are not compared |
| `grip` | a held item slipping out of the hand |
| `limits` | a joint turned further than its `limit` |
| `ground` | a picture, a held item too, below the `ground` line (deeper than it is drawn there) |
| `feet` | feet that slide while they stand (on request: a walk in place slides by design) |
| `reference` | how far the figure is from a drawing (on request) |

A warning that is right as it is can be allowed with a size: it stays quiet until it gets worse.
`check` names what is allowed though nothing is found there any more.

## Files

```
robot/
  skeleton.json   bones, slots, meshes, animations (Spine JSON 4.2 layout)
  images/         the part pictures, cropped
  huesos.json     canvas, clip contracts, feet, grips, limits, the ground, references, allowed warnings
  refs/           drawings to compare with
  .history/       every step, compressed, and every version of the pictures it shows
```

Two huesos processes on one project take turns: one that changes it waits until the other is done,
ones that only read it go together. A change is written whole or not at all, on a full disk too;
if huesos is killed while it moves the files into place, the next command does the rest.

Files may be edited by hand. The next command that changes the project keeps them as a step first
and says so. If they no longer open, or one is gone, `history` still does: `action=goto` brings a
step back, and what that replaces is put into `.history/NNNN-replaced/`.

`new` also reads Spine JSON 3.8 and 4.x. Bones, slots, regions, weighted meshes, two-bone IK, draw
order, events, deform keys and curves are kept. Skins other than the default one, path, transform
and physics constraints, clipping and image sequences are not; the checks list what was left out.

## Export

| Target | You get |
| --- | --- |
| `strip` | a row of cells in one PNG, and a JSON with frame times, loop and events |
| `frames` | a PNG for each frame, and the same JSON. Frames left by a longer export of the clip are removed |
| `video` | an mp4 for a person to look at: cropped to the figure, every frame as long as in the game (needs ffmpeg) |
| `godot_scene` | a Godot 4.4+ scene with no add-ons: Skeleton2D, weighted Polygon2D, AnimationPlayer. Curves stay curves; IK is baked into keys, and the answer lists what was baked |
| `spine` | skeleton JSON 4.2 with its images |

Strips, frames and videos describe themselves in `<anim>.json`, each target in its own folder
unless `out` names another. None of them replaces the JSON of another, or any other file of that
name.

An export runs the checks first and stops on errors unless `force` is set. Without the picture of
a part it stops either way: there is nothing to draw.

## Development

```sh
go test ./...
```

The only dependency is `golang.org/x/image`, for the captions. Some of the tests spoil good files
and ops at random and look that every command still answers; `MANGLE=20000 go test -run Mangled
./internal/tools -timeout 2h` does it for longer.

## License

[MIT](LICENSE-MIT) or [Apache-2.0](LICENSE-APACHE), as you like. The transform maths, the pose
evaluation and the IK come from [Rigby2D](https://github.com/jaisurya-dev-art/rigby2d); see
[NOTICE](NOTICE). Spine is a product of Esoteric Software; huesos reads and writes its published
JSON format. Señor Huesos is not affiliated with or endorsed by either of them.
