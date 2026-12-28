// One in-memory state per registration.
function createState(cfg) {
  return {
    cfg,
    sessionState:{
      spare:undefined,sid:undefined,me:undefined,workspace:undefined,identified:false,
      identityCheck:undefined,discovery:undefined,
    },
    bridgeState:{
      busy:false,ticks:0,timer:undefined,
    },
    turnState:{
      active:undefined,pending:undefined,steering:undefined,last:undefined,lastAnswer:undefined,sequence:0,
      observation:undefined,metadata:new Map(),
    },
    planState:{
      planCheck:undefined,exitDisplay:undefined,planReminder:undefined,desktopCheck:undefined,modeFlight:undefined,
    },
    modelStore:{
      models:undefined,baseline:undefined,startModels:undefined,modelState:undefined,
      gatewayCache:undefined,gatewayLevels:undefined,usedGateway:undefined,gatewayRoute:undefined,
      desktopMenu:undefined,skillGate:undefined,skillRow:undefined,
    },
    creationState:{
      creation:undefined,createTargets:undefined,child:undefined,preparing:undefined,
    },
    reviewState:{
      review:undefined,toolTrace:undefined,reviewPrompts:false,nativeReviews:false,
      nativeScopes:false,nativeReview:undefined,restoredTurn:undefined,
      nativeIdleSent:false,desktopWaitEnabled:false,submittedPrompt:undefined,promptHooks:false,
    },
    questionState:{
      question:undefined,questionSeq:0,
    },
    taskState:{
      tree:undefined,taskSupport:undefined,stoppedTasks:new Map(),
    },
  }
}

const cfg = __TAPIT_SETTINGS__
const {sessionState,turnState,creationState,questionState,planState,modelStore,bridgeState,reviewState,taskState}=createState(cfg)

export { bridgeState, cfg, creationState, modelStore, planState, questionState, reviewState, sessionState, taskState, turnState }
