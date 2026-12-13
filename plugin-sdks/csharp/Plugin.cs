// SPDX-License-Identifier: AGPL-3.0-or-later

using System.Runtime.InteropServices;
using System.Text;

namespace OblivionPlugin;

public static class Plugin
{
    [UnmanagedCallersOnly(EntryPoint = "oblivion_alloc")]
    public static int Alloc(int size)
    {
        if (size <= 0) return 0;
        return (int)Marshal.AllocHGlobal(size);
    }

    [UnmanagedCallersOnly(EntryPoint = "oblivion_handle")]
    public static long Handle(int kind, int ptr, int len)
    {
        byte[] resp = Encoding.UTF8.GetBytes("{\"status\":200,\"body\":{\"plugin\":\"csharp_demo\"}}");
        IntPtr outPtr = Marshal.AllocHGlobal(resp.Length);
        Marshal.Copy(resp, 0, outPtr, resp.Length);
        return ((long)(uint)outPtr << 32) | (uint)resp.Length;
    }
}
