#!/usr/bin/env bash
set -euo pipefail

if (( $# != 2 )); then
    echo 'Usage: rebrew-image-pack.sh PREPARED_UNSHARE_CACHE OUTPUT.tar.gz|OUTPUT.tar.zst' >&2
    exit 2
fi

cache=$(realpath "$1")
output=$(realpath -m "$2")
case $output in
    *.tar.gz) compressor=(gzip -1) ;;
    *.tar.zst) compressor=(zstd -q -3 --long=27 -T2) ;;
    *) echo 'Choose .tar.gz or .tar.zst for the output archive' >&2; exit 2 ;;
esac
scratch=$(mktemp -d "${TMPDIR:-/tmp}/gust-rebrew-pack.XXXXXXXX")
archive=$(mktemp "${output}.XXXXXX")
trap 'rm -rf -- "$scratch"; rm -f -- "$archive"' EXIT

# Pack the admitted immutable images and their tag mapping. Leave the
# launcher, runtime state, Git checkout, project caches and SDK inputs out.
cp "$cache/image-tags.json" "$scratch/image-tags.json"
jq -er '
    if type != "object" or length == 0 or any(.[]; type != "string" or (test("^sha256:[0-9a-f]{64}$") | not))
    then error("expected nonempty admitted Rebrew image digests")
    else .[] | sub("sha256:"; "images-v2/") end
' "$scratch/image-tags.json" | LC_ALL=C sort -u >"$scratch/images"
while IFS= read -r image; do
    test ! -L "$cache/$image"
    test -f "$cache/$image/image.json"
    test -d "$cache/$image/rootfs" && test ! -L "$cache/$image/rootfs"
    exec {lock}<"$cache/$image/in-use.lock"
    flock --shared "$lock"
done <"$scratch/images"

if [[ $output == *.tar.zst ]]; then
    # Put matching image paths together so shared layers compress together.
    (cd "$cache"; while IFS= read -r image; do find "$image" -print0; done <"$scratch/images") \
        | LC_ALL=C sort -z -t/ -k3 >"$scratch/entries"
    entries=(--null --no-recursion --files-from "$scratch/entries")
else
    entries=(--files-from "$scratch/images")
fi
tar --sort=name --numeric-owner -C "$scratch" -cf - image-tags.json \
    -C "$cache" "${entries[@]}" | "${compressor[@]}" >"$archive"
ln -T -- "$archive" "$output"
(cd "$(dirname "$output")" && sha256sum -- "$(basename "$output")")
