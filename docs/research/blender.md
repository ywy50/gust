---
kind: research
topic: rendering with Blender on several computers
audience: contributors
date: 2027-01-02
---

# Can Gust render Blender scenes on workers?

Read 2027-01-02 in the linked sources. **Tested** = run locally with Blender 5.3.1 on Linux x86-64, on the CPU, with small generated scenes, no GPU and no network. Tests settle behavior, never speed. The [design](../designs/blender-rendering.md) uses these findings.

**Yes.** Frames of an animation render independently. One image can also be split. Blender reports success for some wrong frames, so Gust has to check every frame itself.

## Versions

Blender 5.3 is the current release. 5.2 has long-term support until July 2028 and 4.5 until July 2027 ([release notes](https://developer.blender.org/docs/release_notes/)). Listing every file of an image sequence or tiled texture needs [5.2 or later](https://developer.blender.org/docs/release_notes/5.2/python_api/).

## The command line

[Arguments run in the order given](https://docs.blender.org/manual/en/latest/advanced/command_line/arguments.html). Output settings must precede `-f` or `-a`, and `--cycles-device` follows `--`.

**Exit status 0 does not prove a correct frame (tested).**

| Problem | Exit status | Result |
| --- | ---: | --- |
| A texture is missing | 0 | Wrong picture, with a warning in the log |
| A linked library is missing | 0 | Objects are missing, with a warning in the log |
| The scene has no camera | 0 | No picture |
| The scene asks for a GPU and none is enabled | 0 | Renders on the CPU without a message |
| The scene needs a script and scripts are off | 0 | Wrong picture, with a message in the log |
| `--cycles-device OPTIX` without a usable card | 1 | No picture |

Rendering one frame to a video format names the file after the whole range. Several workers would each return a one-frame video with the same name (tested). Render pictures and encode the video once.

## Two renders of one frame

- **File bytes always differ.** Blender stores the date, the render time and the absolute scene path in each picture (tested).
- **Pixels usually match on one machine, with exceptions.** A scene with a normal map differed by less than 0.000001 between runs. With path guiding the difference reached 0.055 (tested). Blender tracks this as [an open issue](https://projects.blender.org/blender/blender/issues/101726).
- **Turning off AVX2 changed pixels** by up to 0.000006 (tested). Whether AVX2 and AVX-512 machines match is unknown.
- **CPU and GPU can differ visibly** in some scenes ([example](https://projects.blender.org/blender/blender/issues/89351)).

A frame can therefore be reused for identical inputs, but not verified by rendering it again and comparing bytes.

## Choosing the CPU or a graphics card

- **"CPU only" is four settings:** the Cycles device, its denoiser, the compositor and the compositor's Denoise node. `--cycles-device CPU` sets only the first.
- **A listed card may not work.** Blender [lists cards whose driver is too old](https://github.com/blender/blender/blob/v5.3.1/intern/cycles/blender/device.cpp). A test render is the only proof.
- OptiX on Linux needs driver 575 or later. HIP, oneAPI and Metal have [their own requirements](https://docs.blender.org/manual/en/latest/render/cycles/gpu_rendering.html). Path guiding works on no GPU.
- EEVEE [has no CPU renderer](https://docs.blender.org/manual/en/latest/render/eevee/limitations/limitations.html). It ran through a software driver here and crashed without an EGL driver (tested).

## Finding every file

`bpy.data.file_path_foreach` lists images, tiles, sequences, fonts, sounds, volumes, caches and linked libraries (tested). It cannot list files opened by scripts, paths computed inside node trees, add-ons, or a color configuration from the environment. Rendering in a sandbox that holds only the listed files turns an omission into a warning that Gust can treat as an error.

Simulations depend on earlier frames and must be [baked first](https://projects.blender.org/blender/blender/issues/161269).

## Starting Blender for every frame

One process per frame reads the scene and its textures every time. A short script kept Blender open, accepted frame numbers in any order and returned identical pixels (tested). Keeping data between frames once caused [black materials after hundreds of renders](https://projects.blender.org/blender/blender/issues/166795), fixed in 5.3.1. Restart the process regularly.

## Splitting one image

Blender supports [sharing the samples of one image between machines](https://docs.blender.org/manual/en/latest/render/cycles/render_settings/sampling.html).

| Method | Compared with a whole render (tested) |
| --- | --- |
| Equal sample ranges, joined, noise removed once afterwards | Within 0.00002 |
| Sample ranges with noise removed before joining | Visible errors, up to 1.12 |
| Regions of the image without adaptive sampling or noise removal | Identical |
| Regions with noise removed before joining | Visible seams |

- **Blender's joining tool is unsafe in 5.3.1.** It dropped every extra pass without a warning and weighted unequal ranges equally (tested). Gust needs its own join.
- **Compositing and the final file format** must also wait until after the join.
- **Splitting can be slower.** Every part loads the whole scene, and adaptive sampling saves less. A Flamenco add-on published [a case where two computers took 147.77 s and one took 138.22 s](https://projects.blender.org/studio/flamenco/issues/104515).

## Scripts, licence and workers

- A `.blend` file can contain Python. Scripts are [off by default](https://docs.blender.org/manual/en/latest/advanced/scripting/security.html) on the command line.
- Blender is GPL and may be copied to workers. Official archives have SHA-256 files. No signature was found.
- The Linux archive is 406 MB and unpacks to 1.3 GB. There is no official ARM64 Linux build.
- Blender 5.3.1 crashes on processors without the RDTSCP instruction, which some virtual machines hide. The [fix](https://projects.blender.org/blender/blender/pulls/168472) came after that release.
- The official build needs X11 libraries even without a window (tested).

## Existing tools

[Flamenco](https://flamenco.blender.org/) is free and comes from Blender's developers. **It is the better choice for most render farms:** several users, a shared drive, Windows or Mac machines, a job queue or a web page. It needs a manager and shared storage, and the [GPU is chosen by hand](https://flamenco.blender.org/faq/) on each worker.

Gust is worth using only for what differs: no server or shared drive, the ordinary Blender command, an error instead of a wrong frame, the same Blender on every worker and resuming from finished frames. No tool was found that reuses frames by comparing their inputs.

## What Gust needs to change

Checked on `9a2a17c`. **Tested** here means an offline probe of Gust's own code.

| Finding | Consequence |
| --- | --- |
| A simulated 40-minute frame with 50 MiB of inputs was stopped after 21 min 40 s (tested). The [limit](../../internal/fleet/pool.go) grows with input size | Stop a job when it makes no progress, never after a fixed time |
| `GUST_ROUTE=remote` renders on the client when every worker fails (tested) | "Workers only" needs its own strict mode |
| One dropped connection retired a healthy worker for the rest of the run (tested) | Reconnect during long animations |
| Pruning removed a recent input although the cache was far below its limit (tested) | Keep scenes that are in use |
| The worker sandbox exposes no graphics card | Add exactly the selected card |
| A 2 GiB scene with 5,000 files fits the limits (tested). The maximum is 8 GiB per job | Report larger scenes clearly |
| [Recorded workers](../reports/sustained-compilation.md) had 4 logical CPUs each, 16 together. The client had 32 | CPU rendering on these workers probably frees the client without finishing sooner. Measure it |

## Not verified

- Memory, disk, graphics cards and upload speed of the real workers.
- Any GPU rendering.
- Equal pixels on processors with different instruction sets.
- Splitting images with hair, volumes, several view layers or Cryptomatte.
