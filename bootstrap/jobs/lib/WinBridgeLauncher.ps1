# Shared launcher for job scripts: starts a process with the token of the user's own desktop shell (explorer), so it
# runs at the same integrity level as the agent and never elevated. Dot-source this file, then call
# Initialize-WinBridgeLauncher once. Nothing Windows-only runs at load time, so ConvertTo-WinBridgeCommandLine can be
# tested on any OS.

# Builds one command line the way CommandLineToArgvW reads it back.
function ConvertTo-WinBridgeArgument {
    param([AllowEmptyString()][Parameter(Mandatory = $true)][string]$Value)
    if ($Value.Length -gt 0 -and $Value -notmatch '[ \t"]') { return $Value }
    $sb = New-Object System.Text.StringBuilder
    [void]$sb.Append('"')
    $backslashes = 0
    $bs = [char]92
    foreach ($ch in $Value.ToCharArray()) {
        if ($ch -eq '\') {
            $backslashes++
        } elseif ($ch -eq '"') {
            # Backslashes right before a quote are doubled so the quote stays literal.
            [void]$sb.Append($bs, $backslashes * 2 + 1).Append('"')
            $backslashes = 0
        } else {
            if ($backslashes -gt 0) { [void]$sb.Append($bs, $backslashes); $backslashes = 0 }
            [void]$sb.Append($ch)
        }
    }
    # Trailing backslashes would otherwise escape the closing quote.
    if ($backslashes -gt 0) { [void]$sb.Append($bs, $backslashes * 2) }
    [void]$sb.Append('"')
    return $sb.ToString()
}

function ConvertTo-WinBridgeCommandLine {
    param(
        [Parameter(Mandatory = $true)][string]$Exe,
        [AllowEmptyCollection()][AllowEmptyString()][string[]]$Arguments = @()
    )
    $parts = @('"' + $Exe + '"')
    foreach ($a in @($Arguments)) { $parts += (ConvertTo-WinBridgeArgument -Value $a) }
    return ($parts -join ' ')
}

# Only the real shell: a process the agent named explorer.exe must never lend its token.
function Get-WinBridgeShellPid {
    $session = (Get-Process -Id $PID).SessionId
    $realShell = Join-Path $env:SystemRoot 'explorer.exe'
    $shell = Get-Process explorer -ErrorAction SilentlyContinue | Where-Object { $_.SessionId -eq $session -and $_.Path -ieq $realShell } | Select-Object -First 1
    if (-not $shell) { throw 'no desktop shell' }
    return $shell.Id
}

function Initialize-WinBridgeLauncher {
    if ('WinBridgeLauncher' -as [type]) { return }
    Add-Type -TypeDefinition @'
using System;
using System.IO;
using System.Text;
using System.Threading.Tasks;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;
public static class WinBridgeLauncher {
    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    struct STARTUPINFO { public int cb; public string lpReserved, lpDesktop, lpTitle; public int dwX, dwY, dwXSize, dwYSize, dwXCountChars, dwYCountChars, dwFillAttribute, dwFlags; public short wShowWindow, cbReserved2; public IntPtr lpReserved2, hStdInput, hStdOutput, hStdError; }
    [StructLayout(LayoutKind.Sequential)]
    struct PROCESS_INFORMATION { public IntPtr hProcess, hThread; public int dwProcessId, dwThreadId; }
    [StructLayout(LayoutKind.Sequential)]
    struct SECURITY_ATTRIBUTES { public int nLength; public IntPtr lpSecurityDescriptor; public bool bInheritHandle; }
    [StructLayout(LayoutKind.Sequential)]
    struct JOBOBJECT_BASIC_LIMIT_INFORMATION { public long PerProcessUserTimeLimit, PerJobUserTimeLimit; public uint LimitFlags; public UIntPtr MinimumWorkingSetSize, MaximumWorkingSetSize; public uint ActiveProcessLimit; public UIntPtr Affinity; public uint PriorityClass, SchedulingClass; }
    [StructLayout(LayoutKind.Sequential)]
    struct IO_COUNTERS { public ulong a, b, c, d, e, f; }
    [StructLayout(LayoutKind.Sequential)]
    struct JOBOBJECT_EXTENDED_LIMIT_INFORMATION { public JOBOBJECT_BASIC_LIMIT_INFORMATION Basic; public IO_COUNTERS Io; public UIntPtr ProcessMemoryLimit, JobMemoryLimit, PeakProcessMemoryUsed, PeakJobMemoryUsed; }
    [DllImport("kernel32.dll", SetLastError = true)] static extern IntPtr OpenProcess(uint access, bool inherit, int pid);
    [DllImport("kernel32.dll")] static extern bool CloseHandle(IntPtr h);
    [DllImport("kernel32.dll", SetLastError = true)] static extern bool CreatePipe(out IntPtr r, out IntPtr w, ref SECURITY_ATTRIBUTES sa, int size);
    [DllImport("kernel32.dll", SetLastError = true)] static extern bool SetHandleInformation(IntPtr h, uint mask, uint flags);
    [DllImport("kernel32.dll", SetLastError = true)] static extern IntPtr CreateJobObject(IntPtr a, string name);
    [DllImport("kernel32.dll", SetLastError = true)] static extern bool SetInformationJobObject(IntPtr job, int cls, ref JOBOBJECT_EXTENDED_LIMIT_INFORMATION info, int len);
    [DllImport("kernel32.dll", SetLastError = true)] static extern bool AssignProcessToJobObject(IntPtr job, IntPtr p);
    [DllImport("kernel32.dll", SetLastError = true)] static extern bool TerminateJobObject(IntPtr job, uint code);
    [DllImport("kernel32.dll", SetLastError = true)] static extern uint ResumeThread(IntPtr t);
    [DllImport("kernel32.dll", SetLastError = true)] static extern uint WaitForSingleObject(IntPtr h, uint ms);
    [DllImport("kernel32.dll", SetLastError = true)] static extern bool GetExitCodeProcess(IntPtr h, out uint code);
    [DllImport("advapi32.dll", SetLastError = true)] static extern bool OpenProcessToken(IntPtr process, uint access, out IntPtr token);
    [DllImport("advapi32.dll", SetLastError = true)] static extern bool DuplicateTokenEx(IntPtr token, uint access, IntPtr attrs, int level, int type, out IntPtr dup);
    [DllImport("advapi32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
    static extern bool CreateProcessWithTokenW(IntPtr token, uint logon, string app, string cmd, uint flags, IntPtr env, string dir, ref STARTUPINFO si, out PROCESS_INFORMATION pi);
    [DllImport("userenv.dll", SetLastError = true)] static extern bool CreateEnvironmentBlock(out IntPtr env, IntPtr token, bool inherit);
    [DllImport("userenv.dll")] static extern bool DestroyEnvironmentBlock(IntPtr env);

    // Starts cmd with the token of process shellPid and returns the new process id; throws on failure.
    public static int Start(int shellPid, string cmd, string dir) {
        IntPtr hp = IntPtr.Zero, tok = IntPtr.Zero, dup = IntPtr.Zero, env = IntPtr.Zero;
        try {
            hp = OpenProcess(0x400, false, shellPid);
            if (hp == IntPtr.Zero) throw new Exception("open shell");
            if (!OpenProcessToken(hp, 0x2, out tok)) throw new Exception("shell token");
            if (!DuplicateTokenEx(tok, 0x2000000, IntPtr.Zero, 2, 1, out dup)) throw new Exception("duplicate token");
            // The user's own environment, built from the token: the app must not inherit the elevated runner's variables.
            if (!CreateEnvironmentBlock(out env, dup, false)) throw new Exception("environment block");
            STARTUPINFO si = new STARTUPINFO(); si.cb = Marshal.SizeOf(si); si.lpDesktop = "winsta0\\default";
            PROCESS_INFORMATION pi;
            if (!CreateProcessWithTokenW(dup, 0, null, cmd, 0x400, env, dir, ref si, out pi)) throw new Exception("create process " + Marshal.GetLastWin32Error());
            CloseHandle(pi.hThread); CloseHandle(pi.hProcess);
            return pi.dwProcessId;
        } finally {
            if (env != IntPtr.Zero) DestroyEnvironmentBlock(env);
            if (dup != IntPtr.Zero) CloseHandle(dup);
            if (tok != IntPtr.Zero) CloseHandle(tok);
            if (hp != IntPtr.Zero) CloseHandle(hp);
        }
    }

    public static string Stdout, Stderr; public static bool TimedOut;
    // Runs cmd hidden with the shell's token, waits up to timeoutMs, and returns its exit code with the output in
    // Stdout/Stderr. The whole process tree lives in a Job Object that dies with this call, so nothing is left behind.
    public static int RunCapture(int shellPid, string cmd, string dir, int timeoutMs) {
        IntPtr hp = IntPtr.Zero, tok = IntPtr.Zero, dup = IntPtr.Zero, env = IntPtr.Zero, job = IntPtr.Zero;
        IntPtr outR = IntPtr.Zero, outW = IntPtr.Zero, errR = IntPtr.Zero, errW = IntPtr.Zero;
        Stdout = ""; Stderr = ""; TimedOut = false;
        if (timeoutMs <= 0) throw new ArgumentException("timeoutMs must be positive");
        SECURITY_ATTRIBUTES sa = new SECURITY_ATTRIBUTES(); sa.nLength = Marshal.SizeOf(sa); sa.bInheritHandle = true;
        try {
            if (!CreatePipe(out outR, out outW, ref sa, 0)) throw new Exception("pipe");
            if (!CreatePipe(out errR, out errW, ref sa, 0)) throw new Exception("pipe");
            // Our read ends must not be inherited by the child.
            SetHandleInformation(outR, 1, 0); SetHandleInformation(errR, 1, 0);
            hp = OpenProcess(0x400, false, shellPid);
            if (hp == IntPtr.Zero) throw new Exception("open shell");
            if (!OpenProcessToken(hp, 0x2, out tok)) throw new Exception("shell token");
            if (!DuplicateTokenEx(tok, 0x2000000, IntPtr.Zero, 2, 1, out dup)) throw new Exception("duplicate token");
            if (!CreateEnvironmentBlock(out env, dup, false)) throw new Exception("environment block");
            job = CreateJobObject(IntPtr.Zero, null);
            JOBOBJECT_EXTENDED_LIMIT_INFORMATION li = new JOBOBJECT_EXTENDED_LIMIT_INFORMATION();
            li.Basic.LimitFlags = 0x2000;
            if (!SetInformationJobObject(job, 9, ref li, Marshal.SizeOf(li))) throw new Exception("job limits " + Marshal.GetLastWin32Error());
            STARTUPINFO si = new STARTUPINFO(); si.cb = Marshal.SizeOf(si); si.lpDesktop = "winsta0\\default";
            si.dwFlags = 0x100; si.hStdOutput = outW; si.hStdError = errW; si.hStdInput = IntPtr.Zero;
            PROCESS_INFORMATION pi;
            // 0x400 unicode environment, 0x4 suspended (so it is in the job before it runs), 0x08000000 no window
            if (!CreateProcessWithTokenW(dup, 0, null, cmd, 0x400 | 0x4 | 0x08000000, env, dir, ref si, out pi)) throw new Exception("create process " + Marshal.GetLastWin32Error());
            try {
                CloseHandle(outW); outW = IntPtr.Zero; CloseHandle(errW); errW = IntPtr.Zero;
                if (!AssignProcessToJobObject(job, pi.hProcess)) { TerminateProcessQuietly(pi.hProcess); throw new Exception("assign job " + Marshal.GetLastWin32Error()); }
                ResumeThread(pi.hThread);
                CappedReader ro = new CappedReader(outR, ConsoleEncoding()); outR = IntPtr.Zero;
                CappedReader re = new CappedReader(errR, ConsoleEncoding()); errR = IntPtr.Zero;
                uint w = WaitForSingleObject(pi.hProcess, (uint)timeoutMs);
                if (w == 0xFFFFFFFF) throw new Exception("wait " + Marshal.GetLastWin32Error());
                TimedOut = w != 0;
                // A stray child (a compiler server, say) would keep the pipes open: end the tree, then wait at most 5 s.
                // Terminating is asynchronous, so wait for the process again before reading its exit code.
                TerminateJobObject(job, 1);
                WaitForSingleObject(pi.hProcess, 5000);
                uint code; GetExitCodeProcess(pi.hProcess, out code);
                Stdout = ro.Finish(5000); Stderr = re.Finish(5000);
                return (int)code;
            } finally {
                CloseHandle(pi.hThread); CloseHandle(pi.hProcess);
            }
        } finally {
            if (outR != IntPtr.Zero) CloseHandle(outR);
            if (errR != IntPtr.Zero) CloseHandle(errR);
            if (outW != IntPtr.Zero) CloseHandle(outW);
            if (errW != IntPtr.Zero) CloseHandle(errW);
            if (job != IntPtr.Zero) CloseHandle(job);
            if (env != IntPtr.Zero) DestroyEnvironmentBlock(env);
            if (dup != IntPtr.Zero) CloseHandle(dup);
            if (tok != IntPtr.Zero) CloseHandle(tok);
            if (hp != IntPtr.Zero) CloseHandle(hp);
        }
    }

    static void TerminateProcessQuietly(IntPtr process) { TerminateProcess(process, 1); }

    [DllImport("kernel32.dll")] static extern uint GetOEMCP();
    // Console tools write in the OEM code page (850, 437...), not the ANSI one, so accents read right only with it.
    static Encoding ConsoleEncoding() {
        try { return Encoding.GetEncoding((int)GetOEMCP()); } catch { return Encoding.Default; }
    }

    // Reads a pipe in the background and keeps at most Cap characters: past that it drops the oldest half, because the
    // end of a build log is where the error is. Finish returns what was read even if the pipe never closed.
    public const int Cap = 1048576;
    sealed class CappedReader {
        readonly StringBuilder buf = new StringBuilder();
        readonly Task task;
        bool dropped;
        public CappedReader(IntPtr handle, Encoding enc) {
            StreamReader r = new StreamReader(new FileStream(new SafeFileHandle(handle, true), FileAccess.Read), enc);
            task = Task.Run(() => {
                char[] chunk = new char[8192]; int n;
                using (r) {
                    while ((n = r.Read(chunk, 0, chunk.Length)) > 0) {
                        lock (buf) {
                            buf.Append(chunk, 0, n);
                            if (buf.Length > Cap) { buf.Remove(0, buf.Length - Cap / 2); dropped = true; }
                        }
                    }
                }
            });
        }
        public string Finish(int waitMs) {
            bool closed;
            try { closed = task.Wait(waitMs); } catch (AggregateException) { closed = true; }
            lock (buf) {
                string s = buf.ToString();
                if (dropped) s = "(output truncated to its last part)\r\n" + s;
                if (!closed) s += "\r\n(pipe not closed; output may be incomplete)";
                return s;
            }
        }
    }
    [DllImport("kernel32.dll")] static extern bool TerminateProcess(IntPtr h, uint code);
}
'@
}
