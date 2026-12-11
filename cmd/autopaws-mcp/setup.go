package main

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const setupInstructions = "Start with setup({}). Follow each checklist and handoff sequentially before application work. Run setup again if the target computer or its display/input-source settings change. Input tools handle the configured post-input delay. Do not add manual sleeps between input and observation."

const setupRunRules = `- [ ] Follow steps in order. Run calls sequentially and await each result.@wait_rule@
`

const setupInputRules = `- [ ] No mouse input or capture changes before setup_pointer; no extra keyboard trials.
`

const setupChecklist = `- [ ] capture_screen({})
- [ ] Confirm capture primary/main or mirrored from already-visible Display settings or the user; do not navigate yet. Otherwise stop and ask.
- [ ] Identify target OS from desktop/settings/user; never browser/host.
- [ ] Linux: setup_linux({}); Windows: setup_windows({}); macOS: setup_macos({}).
- [ ] Failed/uncertain: stop and ask. Never restart earlier checklists.`

const setupLauncherRecovery = `- [ ] Wrong launcher text: capture_screen({}) once. Still wrong: send_key({"key":"escape"}); stop and ask the user to open/focus an idle terminal on capture.
`

const setupKeyboardProbe = `send_key_sequence({"steps":[{"key":"0x1d","modifiers":["shift"]},{"key":"0x1f","modifiers":["shift"]},{"key":"0x20","modifiers":["shift"]},{"key":"0x2d"},{"key":"0x24","modifiers":["shift"]},{"key":"0x13","modifiers":["shift"]}]})`

const setupKeyboardSignatures = "   `Z@#-&P`→`us104`\n" +
	"   `Z\"£-&P`→`uk105`\n" +
	"   `Y\"§ß/P`→`de105`\n" +
	"   `W23)7P`→`fr105`\n" +
	"   `Z\"#-'P`→`jp106`\n" +
	"   `Z\"#+/P`→`se105`\n"

const setupKeyboardCheck = `- [ ] list_keyboard_layouts({}).
- [ ] At the empty prompt, run once without Enter. ` + setupKeyboardProbe + `; capture_screen({}).
- [ ] Match the full input (exclude prompt and cursor) exactly to one listed, error-free map with source "builtin". If unmatched, ambiguous or unreadable, stop and ask for the input source. No retries or more input.

` + setupKeyboardSignatures

const setupKeyboardSelect = `- [ ] Once input is empty, set_keyboard_layout({"layout":"NAME"}) with the matched name. On clearing or selection failure, stop and ask.
`

const setupKeyboardPowerShell = setupKeyboardCheck + `- [ ] @clear_powershell@ Verify empty input.
` + setupKeyboardSelect

const setupKeyboardPOSIX = setupKeyboardCheck + `- [ ] @clear_posix@ Verify empty input.
` + setupKeyboardSelect

const setupPager = `- [ ] More pages: send_key({"key":"space"}); capture_screen({}). Exit any active pager before next command: send_key({"key":"q"}).
`

const setupWindows = setupInputRules + `- [ ] No visible idle PowerShell: @win_run@ Confirm Run focus.
- [ ] If launching: @win_name@ Exact name only: @launch_terminal@
` + setupLauncherRecovery + `- [ ] Require visible, focused idle prompt and empty input on capture. Otherwise stop; ask user to open/move/focus terminal.
` + setupKeyboardPowerShell + `- [ ] Then setup_windows_displays({}).`

const setupMacOS = setupInputRules + `- [ ] No visible idle Terminal: @mac_spotlight@ Confirm Spotlight focus.
- [ ] If launching: @terminal_name@ Exact name only: @launch_terminal@
` + setupLauncherRecovery + `- [ ] Require visible, focused idle prompt and empty input on capture. Otherwise stop; ask user to open/move/focus terminal.
` + setupKeyboardPOSIX + `- [ ] macOS defaults to Natural scrolling, which reverses wheel direction. After setup, positive mouse_scroll amounts scroll down and negative amounts scroll up with Natural scrolling on. Reverse the signs when off. Verify visually away from page edges.
- [ ] Then setup_macos_displays({}).`

const setupLinux = setupInputRules + `- [ ] Keep visible idle terminal. Otherwise, if Ctrl+Alt+T is a known terminal shortcut: @linux_shortcut@
- [ ] If launching without a known shortcut, on GNOME: @gnome_search@ @terminal_name@ Exact name only: @launch_terminal@
` + setupLauncherRecovery + `- [ ] Require visible, focused idle prompt and empty input on capture. Otherwise stop; ask user to open/move/focus terminal.
` + setupKeyboardPOSIX + `- [ ] type_text({"text":"printf '%s\\n' \"$XDG_SESSION_TYPE\" \"$XDG_CURRENT_DESKTOP\"","raw":true})
- [ ] @query_enter@
- [ ] wayland: setup_linux_wayland({}); x11: setup_linux_x11({}). Other result: stop and ask. Do not run both branches.`

const setupWindowsDisplays = `- [ ] type_text({"text":"&{$ErrorActionPreference='Stop';Add-Type -AssemblyName System.Windows.Forms;if(-not('APWM' -as[type])){Add-Type 'using System.Runtime.InteropServices;public class APWM{[DllImport(\"user32.dll\",CharSet=CharSet.Ansi)]public static extern bool EnumDisplaySettings(string n,int i,[In,Out]byte[] d);}'};$r=[Windows.Forms.Screen]::AllScreens|%{$b=New-Object byte[] 156;$b[36]=156;if(![APWM]::EnumDisplaySettings($_.DeviceName,-1,$b)){throw 'Display mode unavailable'};[pscustomobject]@{Primary=$_.Primary;X=[BitConverter]::ToInt32($b,44);Y=[BitConverter]::ToInt32($b,48);Width=[BitConverter]::ToInt32($b,108);Height=[BitConverter]::ToInt32($b,112)}};Clear-Host;$r|Format-Table Primary,X,Y,Width,Height -AutoSize}","raw":true})
- [ ] @windows_query_enter@
- [ ] Use the physical X,Y,Width,Height table for capture rectangle/full span. Width,Height give output pixels PW,PH. Unknown capture: stop and ask; do not navigate.
- [ ] Known geometry: setup_pointer({}); otherwise stop and ask.`

const setupMacOSDisplays = `- [ ] type_text({"text":"system_profiler SPDisplaysDataType | more","raw":true})
- [ ] @query_enter@
` + setupPager + `- [ ] Read capture's active output pixels, scaling and Main Display/Mirror. Keep pixels separate from desktop units. Unclear: stop and ask; do not navigate.
- [ ] Use main/mirrored capture at (0,0) as the initial span; setup_pointer({}) must verify it.`

const setupLinuxWayland = `- [ ] GNOME/Mutter: setup_linux_gnome_wayland({}); finish this checklist here.
- [ ] Other desktops: get capture's active output pixels, desktop rectangle, scaling and full input span from visible settings/user; do not navigate. Preserve the verified keyboard map. No Mutter commands.
- [ ] Known geometry: setup_pointer({}); otherwise stop and ask.`

// Mutter rounds positive scaled mode sizes half up when deriving logical geometry.
const setupLinuxGNOMEWayland = `- [ ] type_text({"text":"busctl --user --no-pager --json=short call org.gnome.Mutter.DisplayConfig /org/gnome/Mutter/DisplayConfig org.gnome.Mutter.DisplayConfig GetCurrentState | python3 -c 'import json,sys\n_,m,l,p=json.load(sys.stdin)[\"data\"];k=p.get(\"layout-mode\",{}).get(\"data\",1)\nassert k in (1,2),\"Unknown layout-mode\"\nM={tuple(s):tuple(v[1:3]) for s,a,_ in m for v in a if v[6].get(\"is-current\",{}).get(\"data\",False)};R=[];P=[]\nfor x,y,s,t,p,o,_ in l:\n z={M[tuple(i)] for i in o};assert len(z)==1,\"Inconsistent mirrored modes\"\n w,h=z.pop();a,b=(h,w) if t%2 else (w,h);d=s if k==1 else 1;a,b=int(a/d+.5),int(b/d+.5)\n R+=[(x,y,a,b)]\n if p:P+=[(x,y,a,b,w,h,t)]\nassert len(P)==1,\"Primary display is ambiguous\"\nx,y,a,b,w,h,t=P[0];assert t==0,\"Capture display must use normal orientation\"\nA=min(i[0] for i in R);B=min(i[1] for i in R);C=max(i[0]+i[2] for i in R);D=max(i[1]+i[3] for i in R)\nresize=(w,h)!=(@capture_width@,@capture_height@)\nassert not resize or len(R)==1,\"Extended capture/target pixels differ\"\ndef origin(x,y):return {k:v for k,v in ((\"x\",x),(\"y\",y)) if v}\ng=dict(width=a,height=b,span=dict(origin(A,B),width=C-A,height=D-B))\nif x or y:g[\"offset\"]=origin(x,y)\nj={\"geometry\":g};prefix=\"set_mouse_mapping(\"\ncall=prefix+json.dumps(j,separators=(\",\",\":\"))+\")\"\ncalls=([\"set_capture_resolution(\"+json.dumps(dict(width=w,height=h),separators=(\",\",\":\"))+\")\"] if resize else [])+[call if len(call)<=110 else prefix+json.dumps(j,indent=1)+\")\"]\nprint(\"\\033[2J\\033[H\"+\"\\n\".join(calls))'","raw":true})
- [ ] @gnome_query_enter@
- [ ] Query failed or tools missing: stop and ask for geometry; do not install anything.
- [ ] No set_capture_resolution printed: native pixels match capture; otherwise its width,height give PW,PH.
- [ ] Save printed calls; keep mapping geometry unchanged. Then setup_pointer({}); execute calls only there.`

const setupLinuxX11 = `- [ ] type_text({"text":"xrandr --query | more","raw":true})
- [ ] @query_enter@
` + setupPager + `- [ ] Record capture's active output pixels, desktop offset/size, scaling and full input span.
- [ ] Known geometry: setup_pointer({}); otherwise stop and ask.`

const setupPointer = `- [ ] capture_screen({}). Obtain physical output pixels PW,PH from target query/settings/user; unknown: stop and ask.
- [ ] Mirrored/single-display mismatch: set_capture_resolution({"width":PW,"height":PH}); capture_screen({}) once. Error: stop.
- [ ] Require screenshot dimensions PW,PH. Still different: stop and ask.
- [ ] get_mouse_mapping({}). Keep matching settings.
- [ ] If different: set_mouse_mapping({"geometry":{"offset":{"x":X,"y":Y},"width":W,"height":H,"span":{"x":SX,"y":SY,"width":SW,"height":SH}}}). Capture: X,Y,W,H. Full span: SX,SY,SW,SH. Use same desktop units. Legacy only when capture fills span.
- [ ] capture_screen({}). Choose two image points X1,Y1 and X2,Y2 far apart in both X and Y; no desktop offsets.
- [ ] @move1@ Verify actual cursor at X1,Y1; otherwise stop.
- [ ] @move2@ Verify actual cursor at X2,Y2; otherwise stop. No clicks until both match.
- [ ] Choose harmless click CX,CY with a visible result.
- [ ] macOS first: @preclick@
- [ ] mouse_click({"x":CX,"y":CY}); capture_screen({}). Verify the click.
- [ ] On failure, stop. Incorrect geometry: ask user to make capture primary/main at upper-left with the highest supported native capture resolution, or mirror.
- [ ] Correct geometry but ignored absolute destinations: ask for KVM restart with -mouse-absolute-refresh.
- [ ] All checks passed: begin the user's task.`

func renderSetup(checklist string, vision bool) string {
	waitRule := ""
	if vision {
		waitRule = " wait_for: require condition_met; otherwise stop without replaying input."
	}
	checklist = strings.ReplaceAll(setupRunRules+checklist, "@wait_rule@", waitRule)
	observed := map[string]struct{ call, condition string }{
		"@win_run@":             {`send_key({"key":"r","modifiers":["super"]})`, "The Run dialog is visible and focused."},
		"@win_name@":            {`type_text({"text":"powershell","raw":true})`, "Typed text is visible in the launcher input."},
		"@mac_spotlight@":       {`send_key({"key":"space","modifiers":["super"]})`, "Spotlight search is visible and focused."},
		"@terminal_name@":       {`type_text({"text":"Terminal","raw":true})`, "Typed text is visible in the launcher input."},
		"@launch_terminal@":     {`send_key({"key":"enter"})`, "A focused terminal with an idle prompt is visible on this screen."},
		"@linux_shortcut@":      {`send_key({"key":"t","modifiers":["ctrl","alt"]})`, "A focused terminal with an idle prompt is visible on this screen."},
		"@gnome_search@":        {`send_key({"key":"super"})`, "GNOME search is visible and focused."},
		"@clear_powershell@":    {`send_key({"key":"home","modifiers":["ctrl"]})`, "The terminal input row is empty."},
		"@clear_posix@":         {`send_key({"key":"0x18","modifiers":["ctrl"]})`, "The terminal input row is empty."},
		"@query_enter@":         {`send_key({"key":"enter"})`, "Command output is visible below the command line."},
		"@windows_query_enter@": {`send_key({"key":"enter"})`, "A physical display table (Primary, X, Y, Width, Height) is visible at the top of the terminal."},
		"@gnome_query_enter@":   {`send_key({"key":"enter"})`, "A set_mouse_mapping call is visible near the top of the terminal."},
		"@move1@":               {`mouse_move({"x":X1,"y":Y1})`, "The mouse cursor is visible on the captured screen."},
		"@move2@":               {`mouse_move({"x":X2,"y":Y2})`, "The mouse cursor is visible on the captured screen."},
		"@preclick@":            {`mouse_move({"x":CX,"y":CY})`, "The mouse cursor is visible on the captured screen."},
	}
	for marker, action := range observed {
		call := action.call
		pointer := marker == "@move1@" || marker == "@move2@" || marker == "@preclick@"
		if vision && !pointer {
			condition, _ := json.Marshal(action.condition)
			call = strings.TrimSuffix(call, "})") + `,"wait_for":` + string(condition) + "})"
		} else {
			call += "; capture_screen({})"
		}
		checklist = strings.ReplaceAll(checklist, marker, call)
	}
	lines := strings.Split(checklist, "\n")
	step := 0
	for i, line := range lines {
		if instruction, ok := strings.CutPrefix(line, "- [ ] "); ok {
			step++
			lines[i] = strconv.Itoa(step) + ". " + instruction
		}
	}
	return strings.Join(lines, "\n")
}

func (owner *toolServer) setupGuide(checklist, mode string) func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, error) {
	checklist = renderSetup(checklist, owner.options.Vision != nil)
	return func(_ context.Context, request *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, error) {
		if mode != "" {
			state := owner.state(request.Session)
			state.mu.Lock()
			state.defaultButtonMode = mode
			state.mu.Unlock()
		}
		return textResult(checklist), nil
	}
}

func (owner *toolServer) setupLinuxGNOMEGuide(_ context.Context, request *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, error) {
	dimensions, err := owner.state(request.Session).snapshot()
	if err != nil {
		return nil, err
	}
	checklist := strings.NewReplacer(
		"@capture_width@", strconv.Itoa(dimensions.width),
		"@capture_height@", strconv.Itoa(dimensions.height),
	).Replace(setupLinuxGNOMEWayland)
	return textResult(renderSetup(checklist, owner.options.Vision != nil)), nil
}
