# 在 Unity 中使用 See

此 UPM 包面向 Unity 2022.3 Editor。请先安装支持 `--see-cli --project` 和 `--goto` 的 See 版本。

## 安装与选择

1. 在 Unity 打开 **Window → Package Manager → + → Add package from disk…**，选择 See 源码中的 `integrations/unity/package.json`。团队使用 Git 依赖时，在包含此包的提交上使用 `https://github.com/EdenFork/see.git?path=/integrations/unity#<提交 SHA>`，将占位符换成实际提交。
2. 在 **Preferences → External Tools → External Script Editor** 选择 **See**。macOS 会查找 `/Applications/See.app` 和 `~/Applications/See.app`。也可以用 **Browse…** 选择 `See.app`、Windows 的 `See.exe` 或 Linux 的 See 可执行文件。每位成员在自己的 Unity 偏好中选择编辑器。
   如果同时安装了发行版和本地构建，先退出正在运行的旧版 See，再用 **Browse…** 选择支持行列定位的构建。See 会把后续请求交给已运行的实例。
3. 双击 Project 窗口中的脚本，或双击 Console 中带源码位置的错误，在 See 工程窗口打开对应文件。行列从 1 开始，Unity 缺省的行或列取 1。**Assets → Open C# Project** 打开当前工程。

## 工程文件

选择 See 后，Unity 在工程根目录生成 `.sln` 和各程序集的 `.csproj`。新增、移动、删除脚本，或变更 `.asmdef`、`.asmref`、编译器响应文件和 DLL 时，See 从当前 Unity 编译图重新生成工程。普通脚本重导入只同步受影响的工程，输出内容相同时保留原文件。需要手动重建时可在 **Preferences → External Tools** 点击 **Regenerate project files**。

包依赖 Unity 的 `com.unity.ide.vscode` 1.2.5（MIT），通过公开的 `VSCodeEditor.ProjectGeneration` 复用程序集引用、编译符号、包来源设置、根命名空间和工程生成回调。See 只向生成器提供 `.sln`、`.csproj` 写入和 Unity 包路径解析，保留已有 `.vscode` 设置。该版本生成传统 MSBuild 工程。macOS 和 Linux 上，若当前 Unity 安装的 Mono 4.7.1 参考程序集目录中有 `mscorlib.dll`，See 会在生成工程时提供 `FrameworkPathOverride`，让 Roslyn 能定位 `.NET Framework v4.7.1`。已有的框架路径设置优先。删除或改名程序集后，解决方案会移除原条目，旧的独立 `.csproj` 可能留在磁盘。

## 核对 Unity 启动参数

在包目录执行下面的命令可以通过 Unity 自带的 Mono 启动参数记录进程，检查带空格、中文、冒号、单双引号和反斜杠的路径，以及单独打开工程的参数。按实际安装位置调整 `u`。

```sh
u=/Applications/Unity/Hub/Editor/2022.3.62f3/Unity.app/Contents
scratch=$(mktemp -d)
"$u/MonoBleedingEdge/bin/mono" "$u/MonoBleedingEdge/lib/mono/4.5/mcs.exe" \
  -r:"$u/Managed/UnityEngine/UnityEditor.CoreModule.dll" \
  -r:"$u/MonoBleedingEdge/lib/mono/4.5/Facades/netstandard.dll" \
  -out:"$scratch/LaunchProbe.exe" Editor/SeeLaunch.cs 'Tests~/LaunchProbe.cs'
MONO_PATH="$u/Managed/UnityEngine" "$u/MonoBleedingEdge/bin/mono" "$scratch/LaunchProbe.exe"
```
