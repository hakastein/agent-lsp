<?php

namespace App\UseCode {
    use App\Net\CodeClient;

    function useCode(CodeClient\Config $cfg): CodeClient
    {
        return new CodeClient();
    }
}

namespace App\UseDoc {
    use App\Net\DocClient;

    /**
     * @param DocClient\Config $cfg
     */
    function useDoc($cfg): DocClient
    {
        return new DocClient();
    }
}

namespace App\UseFunc {
    use App\Net\FuncClient;

    function useFunc(): FuncClient
    {
        FuncClient\helper();
        return new FuncClient();
    }
}

namespace App\UseAlias {
    use App\Net\AliasClient as AC;

    function useAlias(AC\Config $cfg): AC
    {
        return new AC();
    }
}

namespace App\UseGroup {
    use App\Net\{GroupClient, GroupPeer};

    function useGroup(GroupClient\Config $cfg, GroupPeer $peer): GroupClient
    {
        return new GroupClient();
    }
}

namespace App\UseSafe {
    function useSafe(\App\Net\SafeClient\Config $cfg): \App\Net\SafeClient
    {
        return new \App\Net\SafeClient();
    }
}
