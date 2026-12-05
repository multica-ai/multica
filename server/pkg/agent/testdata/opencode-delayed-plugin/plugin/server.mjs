export default {
 id: "delayed-models",
 async setup(ctx) {
  await new Promise(resolve => setTimeout(resolve, 1200));
  await ctx.provider.transform(editor => editor.add({
   info: {id:"acme",name:"Delayed fixture",activation:"enabled",package:"aisdk:delayed-fixture"},
   models: ["reasoner","plain"].map(id=>({
    id, modelID:id, providerID:"acme", name:id,
    capabilities:{tools:true,input:["text"],output:["text"]},
    variants:id==="plain"?[]:["low","medium","high","max"].map(id=>({id,settings:{reasoningEffort:id}})),
    time:{released:0},cost:[],status:"active",enabled:true,limit:{context:200000,output:32000}
   }))
  }));
  // Deterministic, local-only inference for actual ACP warm-session tests.
  // No vendor account, network request, or tool execution is involved.
  await ctx.aisdk.hook("sdk", event => {
   event.sdk = {languageModel: id => ({
    specificationVersion:"v3",provider:"acme",modelId:id,supportedUrls:{},
    doGenerate:async()=>{throw new Error("streaming required")},
    doStream:async()=>({stream:new ReadableStream({start(controller){
     for(const part of [
      {type:"text-start",id:"answer"},
      {type:"text-delta",id:"answer",delta:"DELAYED_FIXTURE_OK"},
      {type:"text-end",id:"answer"},
      {type:"finish",finishReason:{unified:"stop",raw:"stop"},usage:{
       inputTokens:{total:1,noCache:1,cacheRead:0,cacheWrite:0},
       outputTokens:{total:1,text:1,reasoning:0}
      }}
     ]) controller.enqueue(part);
     controller.close();
    }})})
   })};
  }, {providerID:"acme"});
 }
};
