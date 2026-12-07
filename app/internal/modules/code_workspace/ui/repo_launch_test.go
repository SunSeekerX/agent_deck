package ui
import("testing";"time";"context";"agent_deck/internal/core/host")
func TestRepoLaunchDiscardedAfterShutdown(t *testing.T){
 h:=newStubCodeWSHost(t.TempDir(),false);h.allowDesktop=true;m:=New();if err:=m.Init(h);err!=nil{t.Fatal(err)}
 queue:=make(chan func(),8);m.uiUpdateHook=func(f func()){queue<-f};root:=t.TempDir()
 if !m.maybeGuardWorkspaceAgentLaunch(root,host.TerminalLaunchRequest{AgentID:"claude",Command:"claude",WorkDir:root,ForceExternal:true},false,""){t.Fatal("guard bypass")}
 var deliver func();select{case deliver=<-queue:case<-time.After(5*time.Second):t.Fatal("scan timeout")}
 if err:=m.Shutdown(context.Background());err!=nil{t.Fatal(err)};deliver()
 h.mu.Lock();n:=len(h.termReqs);h.mu.Unlock();if n>0{t.Fatal("completed scan launches terminal after module Shutdown")}
}
