---
kind: design
topic: rendering Blender scenes on workers
audience: contributors
status: planned
---

# Render Blender animations and images on workers

## Goal

Put `gust` in front of a Blender command to render on trusted workers. Choose which computers take part and whether they use the CPU or a graphics card. Animations come first, splitting single images last.

## Current behavior

Gust does not render. The [research](../research/blender.md) lists what Gust can reuse, what has to change and what was tested.

## Design

### What the user chooses

| Choice | Options | First available |
| --- | --- | --- |
| Which computers? | Workers only, this computer only | 0.17.0 |
| Which computers? | Automatic | 1.1.0 |
| What renders? | CPU only | 0.17.0 |
| What renders? | GPU only, automatic | 1.1.0 |

- **Workers only is strict.** Gust never renders, joins or removes noise on the client. Without a usable worker it waits or stops, and lists the missing frames.
- **CPU only is complete.** It covers rendering, noise removal and compositing, and hides graphics cards from Blender.
- **Until 1.1.0, `gust blender` without a choice runs the original command** on the client.
- An explicit `--cycles-device` in the command wins. Gust stops if it contradicts the chosen hardware.

The main example is CPU only on workers only, which leaves the client and its graphics card free.

### One frame, one job

1. Run a fixed script in the local Blender. It lists the frames and every file the scene needs, without rendering.
2. Refuse what cannot be distributed correctly, and name the reason: a missing file, an unbaked simulation, video output, an engine other than Cycles or an unknown option.
3. Ask before the first upload of a project. A setting answers this for scripts.
4. Send Blender and the files by hash. Each worker receives a file once.
5. The worker builds the Blender command from checked fields and runs it in the sandbox, without network, at the client's paths. Scripts inside the scene stay off unless the user's command enables them.
6. Accept a frame only if Blender succeeded, exactly the expected picture exists at the expected size and the log reports no missing file or skipped script.
7. Write each frame to the output folder as it arrives and save it in the cache.

This is a typed Blender request beside the compiler requests. A general "run any command" request would open workers to arbitrary programs for the benefit of one tool. Driving Flamenco would add a second server to install.

**Put into the request and cache key from the start:** the kind of device, the part of the image and the kind of work. Only "CPU", "whole" and "render" are valid at first. Later steps add values without a new format.

### Reusing frames

The key covers the Blender build, the scene, its files, the frame, the settings and the device. Starting an interrupted animation again reuses its finished frames. **Any change to the scene file renders every frame again**, because Gust cannot tell which frames the change affects.

A reused frame is an earlier correct render of the same inputs. It is not promised to equal a new render byte for byte.

### Keeping Blender open

A worker keeps Blender running between frames of the same scene and restarts it after a fixed number of frames. Every frame stays a separate job, so a crash costs one frame.

### Graphics cards

Each worker renders a tiny test picture on every kind of device and reports those that work. Results are kept per driver and Blender version. The sandbox exposes only the selected card. One animation uses one kind of device. Mixing requires an explicit setting.

### Automatic scheduling

1. Time one frame on each computer, with each kind of device. These frames count toward the result.
2. Choose the kind of device that finishes the whole job first.
3. Give the next frame to a computer that becomes free. The client renders at most one frame at a time.
4. When no frame is left to start, repeat a slow one on a faster computer and keep the first result.

### One image on several workers

1. Give each worker an equal share of the samples, with noise removal off.
2. Join the parts with Gust's own weighted join.
3. Remove noise, composite and write the requested format once.
4. Split only if the measured loading time leaves a gain. Otherwise render the image whole on one worker and trace the reason.

## Settings

Options for the computers and the hardware, and one for the first upload. Step 6 names them.

## Failure handling

| Problem | Result |
| --- | --- |
| Worker lost during a frame | Another worker renders that frame. Reconnect to the lost worker later |
| Blender makes no progress | Stop the frame and try another worker |
| The same frame fails on two workers | Stop, show Blender's log and keep all finished frames |
| A texture, library or add-on is missing | Stop before rendering when it is listed, otherwise reject the frame |
| The worker's disk is full | Render the frame on another worker |
| No worker can be used in workers-only mode | Stop with the list of missing frames |
| Ctrl+C | Every Blender process ends. Finished frames stay |

## Implementation steps

The [plan](../roadmaps/plan.md#7-rendering-with-blender) tracks these. Each can merge alone.

1. Measure the workers: processor, memory, disk, graphics cards and transfer speed. Start step 3 only if the results justify it.
2. Record the rules for rendering as a [decision](../INDEX.md#requirements-and-decisions).
3. Long jobs with progress instead of a fixed time limit.
4. Find every file a scene needs.
5. Render one frame on a worker.
6. Render animations on workers only.
7. Free-space checks, and no pruning of scenes in use.
8. Keep Blender open between frames.
9. Prove it on real workers.
10. Detect graphics cards that work.
11. Render on graphics cards.
12. Automatic choice of computers and hardware.
13. Split one image by samples and join it.
14. Remove noise and composite after joining.
15. Split only when it is faster.

## Checks

- **Workers only:** with every worker stopped, no Blender render process starts on the client and the command fails.
- **Recovery:** a worker killed during an animation still leaves every frame complete. Stopping after five frames and starting again reuses five.
- **Wrong frames:** a missing texture, library, camera or script each fails.
- **Long frames:** on a simulated clock, a three-hour frame with progress finishes and a silent one stops.
- **Pictures:** compare decoded pixels with plain Blender within a stated tolerance, never file bytes.
- **Devices:** a card with a broken driver is reported as unusable. Every frame of a job names the same kind of device.
- **Scheduling:** on a simulated clock with computers of different speeds, the total stays within a stated margin of the best plan.
- **Split images:** the joined image matches a whole render within a stated tolerance. A lost part is the only one repeated.

## Measurement

Commit a protocol before the first run. Compare plain Blender on the client with workers only for a light and a heavy scene. Include uploads, client CPU use, memory per worker and time per frame. Report when the client alone is faster.

## Out of scope

- Replacing Flamenco for several users, job queues or Windows and Mac workers.
- EEVEE and Workbench.
- Baking simulations.

## Open questions

- **Are the workers large enough?** Step 1 answers this.
- **May a private or client project go to workers?** The owner decides. Until then Gust asks for every project.
- **Which rules change?** The [requirements](../prds/0001-gust.md#not-goals) exclude user programs on workers and promise a fallback to the client. [Cached results](../../AGENTS.md#compiler-and-worker-boundaries) exclude program output. Step 2 settles the exception for rendering.
- **Do processors with different instruction sets give equal pictures?** Step 9 compares them.
