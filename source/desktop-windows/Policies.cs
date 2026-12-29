// SPDX-License-Identifier: AGPL-3.0-only
using System;
using System.Collections.Generic;
using System.Linq;
using System.Text;
using System.Web.Script.Serialization;

namespace KamiyaDown.Desktop {
 public sealed class NavigationState {
  public bool Ready, Busy;
  public void Provisional() { Busy = false; }
  public void Committed() { Ready = false; Busy = false; }
 }
 public static class Policy {
  public static readonly JavaScriptSerializer Json = new JavaScriptSerializer { MaxJsonLength = 65536 };
  public static bool Own(string text, Uri origin) {
   Uri u; return origin != null && Uri.TryCreate(text, UriKind.Absolute, out u) && u.UserInfo == "" &&
    u.Scheme == origin.Scheme && System.String.Equals(u.Host, origin.Host, StringComparison.OrdinalIgnoreCase) && u.Port == origin.Port;
  }
  public static string Route(string text, Uri origin, bool main, bool popup, bool top, bool user, bool download = false) {
   Uri u; if (!Uri.TryCreate(text, UriKind.Absolute, out u) || u.UserInfo != "") return "block";
   if (text == "about:blank") return "allow";
   bool own = Own(text, origin);
   if (text.StartsWith("blob:", StringComparison.Ordinal) && Own(text.Substring(5), origin)) return download ? "download" : "allow";
   string h = u.Host.ToLowerInvariant();
   bool local = h == "localhost" || h.EndsWith(".localhost") || h.StartsWith("127.") || h.Contains(":") ||
    h.All(c => Char.IsDigit(c) || c == '.') || h.StartsWith("0x") || h.EndsWith(".local") || !h.Contains(".");
   if (!own && !(u.Scheme == "https" && !local)) return "block";
   if (download) return "download";
   if (!top) return own && !main ? "block" : "allow";
   if (own) return !main || popup ? "mainWindow" : "allow";
   if (main || popup) return user || popup ? "auxiliary" : "block";
   return "allow";
  }
  public static bool Command(string command) { return command == "newDownload" || command == "tasks" || command == "settings"; }
  public static string Shortcut(int key,bool control,bool shift,bool alt){
   if(control&&!alt){
    if(!shift){if(key==78)return "newDownload";if(key==50)return "tasks";if(key==188)return "settings";if(key==82)return "reload";if(key==48)return "zoomReset";}
    if(key==187||key==107)return "zoomIn";if(key==189||key==109)return "zoomOut";
   }
   if(alt&&!control&&!shift){if(key==37)return "back";if(key==39)return "forward";}
   return null;
  }
  public static string String(IDictionary<string, object> value, string key) { object v; return value != null && value.TryGetValue(key, out v) ? v as string : null; }
  public static bool Request(IDictionary<string, object> value, string nonce, out string id, out string channel) {
   id = String(value, "id"); channel = String(value, "channel");
   if(value==null)return false;
   var body = value.ContainsKey("body") ? value["body"] as IDictionary<string, object> : null;
   return value.Count == 4 && String(value, "nonce") == nonce && id != null && System.Text.RegularExpressions.Regex.IsMatch(id,"^[a-f0-9]{32}-[0-9]{1,16}$") &&
    body != null && ((body.Count == 1 && ((channel == "desktopNavigation" && String(body, "action") == "ready") ||
     (channel == "directoryPicker" && String(body, "action") == "chooseDirectory"))) ||
     (channel=="appearance"&&body.Count==2&&String(body,"action")=="set"&&AppearanceStore.Valid(String(body,"value"))));
  }
  public static string Quote(string value) {
   var b = new StringBuilder("\""); int slashes = 0;
   foreach (char c in value) {
    if (c == '\\') { slashes++; continue; }
    b.Append('\\', c == '"' ? slashes * 2 + 1 : slashes); b.Append(c); slashes = 0;
   }
   b.Append('\\', slashes * 2); return b.Append('"').ToString();
  }
  public static string Filename(string value) {
   string clean = new string((value ?? "").Where(c => !Char.IsControl(c)).ToArray()).Replace('\\', '/');
   string leaf = clean.Split('/').Last();
   foreach (char c in System.IO.Path.GetInvalidFileNameChars()) leaf = leaf.Replace(c, '_');
   return System.String.IsNullOrWhiteSpace(leaf) || leaf == "." || leaf == ".." ? "下载文件" : leaf;
  }
 }
}
