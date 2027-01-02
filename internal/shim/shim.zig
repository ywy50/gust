const std = @import("std");
const delegate = @import("delegate.zig");

const socket_env = "GUST_INTERNAL_SOCKET";
const real_env = "GUST_INTERNAL_ZIG";
const max_request = 4 << 20;
const max_reply = 32 << 20;

const Reply = struct {
    socket: std.Io.net.Stream,
    data: []const u8,
};

fn eligible(args: []const []const u8) bool {
    if (args.len < 2) return false;
    // Zig's build system passes a long command as COMMAND @FILE. The
    // coordinator checks the file, which then contains --listen=-.
    const file = args.len == 2 and std.mem.startsWith(u8, args[1], "@");
    const listen = std.mem.eql(u8, args[args.len - 1], "--listen=-");
    for ([_][]const u8{ "build-exe", "build-lib", "build-obj", "test", "test-obj" }) |name| {
        if (std.mem.eql(u8, args[0], name)) return file or listen;
    }
    return listen and std.mem.eql(u8, args[0], "translate-c");
}

fn compile(init: std.process.Init, args: []const []const u8) !Reply {
    const allocator = init.arena.allocator();
    const io = init.io;
    if (!eligible(args)) return error.Pass;
    const address = try std.Io.net.UnixAddress.init(init.environ_map.get(socket_env) orelse return error.Pass);
    const stream = try address.connect(io);
    errdefer stream.close(io);
    const cwd = try std.process.currentPathAlloc(io, allocator);
    var len = cwd.len;
    for (args) |arg| len += 1 + arg.len;
    if (len > max_request) return error.Pass;
    var wbuf: [4096]u8 = undefined;
    var writer = stream.writer(io, &wbuf);
    try writer.interface.writeInt(u32, @intCast(len), .little);
    try writer.interface.writeAll(cwd);
    for (args) |arg| {
        try writer.interface.writeByte(0);
        try writer.interface.writeAll(arg);
    }
    try writer.interface.flush();
    var rbuf: [4096]u8 = undefined;
    var reader = stream.reader(io, &rbuf);
    const n = try reader.interface.takeInt(u32, .little);
    if (n == 0 or n > max_reply) return error.Pass;
    const result = try allocator.alloc(u8, n);
    try reader.interface.readSliceAll(result);
    return .{ .data = result, .socket = stream };
}

pub fn main(init: std.process.Init) !void {
    const a = init.arena.allocator();
    const args = try init.minimal.args.toSlice(a);
    if (args.len == 0) return error.MissingCompiler;
    try delegate.dispatch(init, args);
    const reply = compile(init, args[1..]) catch {
        const argv = try a.alloc([]const u8, args.len);
        argv[0] = try a.dupe(u8, init.environ_map.get(real_env) orelse return error.MissingCompiler);
        for (args[1..], 1..) |arg, i| argv[i] = arg;
        _ = init.environ_map.swapRemove(real_env);
        _ = init.environ_map.swapRemove(socket_env);
        return std.process.replace(init.io, .{ .argv = argv, .environ_map = init.environ_map });
    };
    defer reply.socket.close(init.io);
    var input: [16]u8 = undefined;
    var reader = std.Io.File.stdin().readerStreaming(init.io, &.{});
    try reader.interface.readSliceAll(&input);
    var update_exit: [16]u8 = @splat(0);
    update_exit[0] = 1;
    if (!std.mem.eql(u8, &input, &update_exit)) return error.InvalidRequest;
    try std.Io.File.stdout().writeStreamingAll(init.io, reply.data);
    var ack = reply.socket.writer(init.io, &.{});
    try ack.interface.writeAll(&.{1});
    try ack.interface.flush();
}

test eligible {
    try std.testing.expect(eligible(&.{ "build-exe", "@args" }));
    try std.testing.expect(eligible(&.{ "translate-c", "a.h", "--listen=-" }));
    for ([_][]const []const u8{
        &.{"build-exe"},
        &.{ "build-exe", "a.zig" },
        &.{ "build-exe", "@args", "a.zig" },
        &.{ "translate-c", "@args" },
        &.{ "fetch", "--listen=-" },
    }) |args| try std.testing.expect(!eligible(args));
}

test {
    _ = delegate;
}
